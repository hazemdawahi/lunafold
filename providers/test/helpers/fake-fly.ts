// In-process fake of the Fly Machines API, built from docs/research/fly.md §1 and the Fly OpenAPI spec: apps,
// machines (states, versions, events, leases, waits), volumes, secrets, deploy tokens, token info and regions, with
// per-action rate limits and failure injection. Time is Date.now()/setTimeout, so vitest fake timers drive it.
import { FLY_API_BASE } from "../../src/fly/api.ts";

type Json = Record<string, unknown>;

export interface FakeEvent {
  id: string;
  type: string;
  status: string;
  source: string;
  timestamp: number;
  version: string;
  request?: Json;
}

/** What a start does: run, crash after starting, exit before starting, fail to launch, or stay `starting`. */
export interface Boot {
  bootMs: number;
  outcome: "run" | "crash" | "boot-crash" | "fail" | "hang";
  crashAfterMs?: number;
  exitCode?: number;
  oomKilled?: boolean;
}

export interface FakeMachine {
  id: string;
  name: string;
  region: string;
  state: string;
  version: string;
  config: Json;
  events: FakeEvent[];
  lease: { nonce: string; expiresAt: number } | undefined;
  updatedAt: number;
  createdAt: number;
  minSecretsVersion: number | undefined;
  boot: Boot;
  /** ms from the stop request to `stopped` (capped by the stop timeout, then killed) */
  stopMs: number;
  timers: ReturnType<typeof setTimeout>[];
}

export interface FakeVolume {
  id: string;
  name: string;
  region: string;
  size_gb: number;
  encrypted: boolean;
  state: string;
  attached_machine_id: string | null;
}

export interface FakeApp {
  name: string;
  orgSlug: string;
  machines: Map<string, FakeMachine>;
  volumes: Map<string, FakeVolume>;
  secrets: Map<string, string>;
  secretsVersion: number;
}

export interface FakeToken {
  value: string;
  id: string;
  orgSlug: string;
  orgName: string;
  app?: string;
  expiresAt?: number;
}

export interface RecordedRequest {
  method: string;
  path: string;
  action: string;
  query: Record<string, string>;
  headers: Record<string, string>;
  body: unknown;
  at: number;
}

export interface Injected {
  status?: number;
  body?: unknown;
  headers?: Record<string, string>;
  /** Reject like a dropped connection. */
  network?: boolean;
  /** Never answer (until the request is aborted). */
  hang?: boolean;
}

interface Waiter {
  machine: FakeMachine;
  states: string[];
  resolve: (r: Response) => void;
  timer: ReturnType<typeof setTimeout>;
}

const CROCKFORD = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";
const WAIT_STATES = ["started", "stopped", "suspended", "destroyed", "failed", "archived", "settled"];
const SETTLED = ["started", "stopped", "suspended", "failed", "destroyed", "archived"];
const SIGNALS = ["SIGHUP", "SIGINT", "SIGQUIT", "SIGKILL", "SIGUSR1", "SIGUSR2", "SIGTERM"];
const DOWN = ["created", "stopped", "suspended", "failed", "archived"];

export const REGIONS = [
  { code: "ams", name: "Amsterdam, Netherlands", deprecated: true, latitude: 52.37, longitude: 4.9 },
  { code: "arn", name: "Stockholm, Sweden", deprecated: true, latitude: 59.65, longitude: 17.93 },
  { code: "cdg", name: "Paris, France", deprecated: true, latitude: 48.86, longitude: 2.35 },
  { code: "dfw", name: "Dallas, Texas (US)", deprecated: true, latitude: 32.78, longitude: -96.8 },
  { code: "ewr", name: "Secaucus, NJ (US)", deprecated: true, latitude: 40.79, longitude: -74.06 },
  { code: "fra", name: "Frankfurt, Germany", deprecated: false, latitude: 50.11, longitude: 8.68 },
  { code: "gru", name: "Sao Paulo, Brazil", deprecated: true, latitude: -23.55, longitude: -46.63 },
  { code: "iad", name: "Ashburn, Virginia (US)", deprecated: false, latitude: 39.04, longitude: -77.49 },
  { code: "jnb", name: "Johannesburg, South Africa", deprecated: true, latitude: -26.2, longitude: 28.05 },
  { code: "lax", name: "Los Angeles, California (US)", deprecated: true, latitude: 34.05, longitude: -118.24 },
  { code: "lhr", name: "London, United Kingdom", deprecated: false, latitude: 51.51, longitude: -0.13 },
  { code: "nrt", name: "Tokyo, Japan", deprecated: false, latitude: 35.68, longitude: 139.69 },
  { code: "ord", name: "Chicago, Illinois (US)", deprecated: true, latitude: 41.88, longitude: -87.63 },
  { code: "sin", name: "Singapore, Singapore", deprecated: false, latitude: 1.35, longitude: 103.82 },
  { code: "sjc", name: "San Jose, California (US)", deprecated: false, latitude: 37.34, longitude: -121.89 },
  { code: "syd", name: "Sydney, Australia", deprecated: true, latitude: -33.87, longitude: 151.21 },
  { code: "yyz", name: "Toronto, Canada", deprecated: true, latitude: 43.65, longitude: -79.38 },
].map((r) => ({ ...r, requires_paid_plan: false, gateway_available: true }));

export const SMALL_GUEST = { cpu_kind: "shared", cpus: 2, memory_mb: 4096 };

export class FakeFly {
  readonly apps = new Map<string, FakeApp>();
  readonly tokens = new Map<string, FakeToken>();
  readonly requests: RecordedRequest[] = [];
  regions: Json[] = REGIONS.map((r) => ({ ...r }));
  nearest = "ewr";
  /**
   * Answer machines as Fly does when their host is unreachable (spec, Machine): `host_status` unreachable, `config` null
   * with the last known one in `incomplete_config`, and `updated_at` as Go's zero time.
   */
  hostUnreachable = false;
  /** Status of a wait that timed out (error `deadline_exceeded: …`): the spec documents only 200 and 400 for it. */
  waitTimeoutStatus = 408;
  /** The next lease requests answer 412, as when the machine or its lease changed during acquisition (spec). */
  leaseChanges = 0;
  /** Reads of a new app (GET /apps/{name}, its volumes) that answer 404 before Fly serves it: a create can come first. */
  newAppHiddenReads = 0;
  /** 404 reads left for each new app, by name. */
  readonly hiddenApps = new Map<string, number>();
  /** GET /apps/{name} spells these organizations' slugs so ("personal" or the real slug: requests take both). */
  readonly orgSlugAnswers = new Map<string, string>();
  /** Requests answered 429 because they exceeded the documented rate limits. */
  rateLimitViolations: RecordedRequest[] = [];
  private readonly injected: { action: string; answer: Injected; times: number }[] = [];
  /** Create App answers by Idempotency-Key. */
  readonly idempotency = new Map<string, Json>();
  private readonly buckets = new Map<string, { tokens: number; at: number }>();
  private waiters: Waiter[] = [];
  private seq = 0;

  readonly fetch: typeof fetch = (input, init) => this.handle(String(input instanceof Request ? input.url : input), init);

  addToken(t: Omit<FakeToken, "id">): FakeToken {
    const token = { ...t, id: `tok_${this.next()}` };
    this.tokens.set(token.value, token);
    return token;
  }

  addApp(name: string, orgSlug = "personal"): FakeApp {
    const app: FakeApp = { name, orgSlug, machines: new Map(), volumes: new Map(), secrets: new Map(), secretsVersion: 0 };
    this.apps.set(name, app);
    return app;
  }

  addMachine(app: FakeApp, opts: { state?: string; region?: string; config?: Json; name?: string; boot?: Boot; stopMs?: number } = {}): FakeMachine {
    const now = Date.now();
    const m: FakeMachine = {
      id: this.machineId(),
      name: opts.name ?? "lunafold-runner",
      region: opts.region ?? "iad",
      state: opts.state ?? "stopped",
      version: this.ulid(),
      config: opts.config ?? { image: "ghcr.io/hazemdawahi/lunafold-machine:0.1.0@sha256:" + "a".repeat(64), guest: { ...SMALL_GUEST }, env: {} },
      events: [],
      lease: undefined,
      updatedAt: now,
      createdAt: now,
      minSecretsVersion: undefined,
      boot: opts.boot ?? { bootMs: 2000, outcome: "run" },
      stopMs: opts.stopMs ?? 3000,
      timers: [],
    };
    this.event(m, "launch", m.state, "user");
    app.machines.set(m.id, m);
    return m;
  }

  /** The next `times` requests of `action` get `answer` instead of the normal handling. */
  inject(action: string, answer: Injected, times = 1): void {
    this.injected.push({ action, answer, times });
  }

  /** Adds an event to the machine (e.g. an old exit) as flyd would. */
  event(m: FakeMachine, type: string, status: string, source: string, request?: Json): FakeEvent {
    const e: FakeEvent = { id: this.ulid(), type, status, source, timestamp: Date.now(), version: m.version, ...(request ? { request } : {}) };
    m.events.push(e);
    return e;
  }

  exit(m: FakeMachine, exitCode: number, oomKilled = false, requestedStop = false): void {
    const exitEvent = { exit_code: exitCode, oom_killed: oomKilled, requested_stop: requestedStop, exited_at: new Date().toISOString() };
    this.event(m, "exit", "stopped", "flyd", { exit_event: exitEvent, restart_count: 0 });
  }

  calls(action?: string): RecordedRequest[] {
    return action === undefined ? this.requests : this.requests.filter((r) => r.action === action);
  }

  machine(appName: string, id: string): FakeMachine {
    const m = this.apps.get(appName)?.machines.get(id);
    if (!m) throw new Error(`no machine ${appName}/${id}`);
    return m;
  }

  // --- request handling ---

  private async handle(url: string, init: RequestInit = {}): Promise<Response> {
    const method = (init.method ?? "GET").toUpperCase();
    const u = new URL(url);
    if (!url.startsWith(FLY_API_BASE + "/")) return json(404, { error: "unknown host or path" });
    const path = u.pathname.slice(new URL(FLY_API_BASE).pathname.length);
    const headers: Record<string, string> = {};
    new Headers(init.headers).forEach((v, k) => {
      headers[k] = v;
    });
    const body = typeof init.body === "string" && init.body !== "" ? JSON.parse(init.body) : undefined;
    const query = Object.fromEntries(u.searchParams.entries());
    const route = ROUTES.find((r) => r.method === method && r.pattern.test(path));
    const req: RecordedRequest = { method, path, action: route?.action ?? "unknown", query, headers, body, at: Date.now() };
    this.requests.push(req);
    if (!route) return json(404, { error: `no route ${method} ${path}` });

    const injected = this.injected.find((i) => i.action === route.action && i.times > 0);
    if (injected) {
      injected.times--;
      const a = injected.answer;
      if (a.network) throw new TypeError("fetch failed");
      if (a.hang) return hang(init.signal);
      return json(a.status ?? 500, a.body, a.headers);
    }
    const params = route.pattern.exec(path)?.slice(1).map(decodeURIComponent) ?? [];
    if (!this.allow(route.action, params.join("/"))) {
      this.rateLimitViolations.push(req);
      return json(429, { error: "rate limit exceeded" }, { "retry-after": "1" });
    }
    if (route.action !== "regions") {
      const denied = this.authorize(headers.authorization, route.action, params[0]);
      if (denied) return denied;
    }
    return route.handle(this, { params, query, body, headers, signal: init.signal ?? undefined });
  }

  /** machine.md §3.1: 1 request/s per action per machine with bursts to 3; Get Machine 5/s with bursts to 10. */
  private allow(action: string, target: string): boolean {
    const [rate, burst] = action === "get_machine" ? [5, 10] : [1, 3];
    const key = `${action}:${target}`;
    const now = Date.now();
    const b = this.buckets.get(key) ?? { tokens: burst, at: now };
    b.tokens = Math.min(burst, b.tokens + ((now - b.at) * rate) / 1000);
    b.at = now;
    this.buckets.set(key, b);
    if (b.tokens < 1 - 1e-9) return false;
    b.tokens -= 1;
    return true;
  }

  private authorize(header: string | undefined, action: string, app: string | undefined): Response | undefined {
    const token = header === undefined ? undefined : this.tokens.get(header);
    if (!token) return json(401, { error: "unauthorized" });
    if (token.expiresAt !== undefined && Date.now() >= token.expiresAt) return json(401, { error: "token has expired" });
    if (token.app !== undefined && (action === "create_app" || (app !== undefined && action !== "tokens_current" && app !== token.app))) {
      return json(403, { error: "unauthorized: the token is limited to another app" });
    }
    if (app !== undefined && action !== "create_app" && action !== "tokens_current") {
      const a = this.apps.get(app);
      if (a && a.orgSlug !== token.orgSlug) return json(404, { error: "app not found" });
    }
    return undefined;
  }

  // --- state machine ---

  transition(m: FakeMachine, state: string, event?: { type: string; source: string; request?: Json }): void {
    m.state = state;
    m.updatedAt = Date.now();
    if (event) this.event(m, event.type, state, event.source, event.request);
    this.notify(m);
  }

  private notify(m: FakeMachine): void {
    for (const w of [...this.waiters]) {
      if (w.machine !== m || !w.states.includes(m.state)) continue;
      clearTimeout(w.timer);
      this.waiters = this.waiters.filter((x) => x !== w);
      w.resolve(json(200, { ok: true, state: m.state, version: m.version, event_id: m.events.at(-1)?.id }));
    }
  }

  later(m: FakeMachine, ms: number, fn: () => void): void {
    m.timers.push(setTimeout(fn, ms));
  }

  cancelTimers(m: FakeMachine): void {
    for (const t of m.timers) clearTimeout(t);
    m.timers = [];
  }

  boot(m: FakeMachine): void {
    this.cancelTimers(m);
    this.transition(m, "starting", { type: "start", source: "user" });
    const b = m.boot;
    this.later(m, b.bootMs, () => {
      switch (b.outcome) {
        case "run":
          this.transition(m, "started", { type: "start", source: "flyd" });
          break;
        case "crash":
          this.transition(m, "started", { type: "start", source: "flyd" });
          this.later(m, b.crashAfterMs ?? 1000, () => {
            this.exit(m, b.exitCode ?? 1, b.oomKilled ?? false);
            this.transition(m, "stopped");
          });
          break;
        case "boot-crash":
          this.exit(m, b.exitCode ?? 1, b.oomKilled ?? false);
          this.transition(m, "stopped");
          break;
        case "fail":
          this.transition(m, "failed", { type: "launch", source: "flyd" });
          break;
        case "hang":
          break;
      }
    });
  }

  halt(m: FakeMachine, timeoutS: number): void {
    this.cancelTimers(m);
    this.transition(m, "stopping", { type: "stop", source: "user" });
    this.later(m, Math.min(m.stopMs, timeoutS * 1000), () => {
      this.exit(m, m.stopMs > timeoutS * 1000 ? 137 : 0, false, true);
      this.transition(m, "stopped");
    });
  }

  addWaiter(m: FakeMachine, states: string[], timeoutS: number): Promise<Response> {
    return new Promise((resolve) => {
      const timer = setTimeout(() => {
        this.waiters = this.waiters.filter((w) => w.timer !== timer);
        resolve(json(this.waitTimeoutStatus, { error: "deadline_exceeded: machine did not reach the requested state" }));
      }, timeoutS * 1000);
      this.waiters.push({ machine: m, states, resolve, timer });
    });
  }

  machineJson(m: FakeMachine): Json {
    const current = m.events.filter((e) => e.version === m.version).slice(-5).reverse();
    return {
      id: m.id,
      name: m.name,
      state: m.state,
      region: m.region,
      version: m.version,
      instance_id: m.version,
      config: this.hostUnreachable ? null : structuredClone(m.config),
      ...(this.hostUnreachable ? { incomplete_config: structuredClone(m.config) } : {}),
      host_status: this.hostUnreachable ? "unreachable" : "ok",
      image_ref: { registry: "ghcr.io", repository: "hazemdawahi/lunafold-machine", tag: "0.1.0" },
      events: current.map(eventJson),
      created_at: new Date(m.createdAt).toISOString(),
      updated_at: this.hostUnreachable ? "0001-01-01T00:00:00Z" : new Date(m.updatedAt).toISOString(),
    };
  }

  ulid(): string {
    let t = Date.now();
    let time = "";
    for (let i = 0; i < 10; i++) {
      time = CROCKFORD[t % 32] + time;
      t = Math.floor(t / 32);
    }
    let n = ++this.seq;
    let rest = "";
    for (let i = 0; i < 16; i++) {
      rest = CROCKFORD[n % 32] + rest;
      n = Math.floor(n / 32);
    }
    return time + rest;
  }

  next(): number {
    return ++this.seq;
  }

  private machineId(): string {
    return (0x1857000000000 + this.next()).toString(16).padStart(14, "0");
  }

  findMachine(app: string, id: string): FakeMachine | undefined {
    const m = this.apps.get(app)?.machines.get(id);
    return m && m.state !== "destroyed" ? m : undefined;
  }
}

interface Ctx {
  params: string[];
  query: Record<string, string>;
  body: any;
  headers: Record<string, string>;
  signal: AbortSignal | undefined;
}

interface Route {
  method: string;
  pattern: RegExp;
  action: string;
  handle(f: FakeFly, c: Ctx): Response | Promise<Response>;
}

const M = "/apps/([^/]+)/machines/([^/]+)";

const ROUTES: Route[] = [
  { method: "GET", pattern: /^\/platform\/regions$/, action: "regions", handle: (f) => json(200, { Regions: f.regions, nearest: f.nearest }) },
  {
    method: "GET",
    pattern: /^\/tokens\/current$/,
    action: "tokens_current",
    handle: (f, c) => {
      const t = f.tokens.get(c.headers.authorization ?? "") as FakeToken;
      const info: Json = { org_slug: t.orgSlug, organization: t.orgName, token_id: t.id, user: "abc1234" };
      if (t.app) info.apps = [t.app];
      return json(200, { tokens: [info] });
    },
  },
  {
    // `limit` (1–5000) turns on paging; `cursor` (from next_cursor) needs it. An app-scoped token sees its app only.
    method: "GET",
    pattern: /^\/apps$/,
    action: "list_apps",
    handle: (f, c) => {
      const t = f.tokens.get(c.headers.authorization ?? "") as FakeToken;
      const org = c.query.org_slug;
      if (org !== undefined && org !== t.orgSlug) return json(403, { error: "unauthorized for organization" });
      const limit = c.query.limit === undefined ? undefined : Number(c.query.limit);
      if (limit !== undefined && (!Number.isInteger(limit) || limit < 1 || limit > 5000)) return json(400, { error: "limit must be between 1 and 5000" });
      if (c.query.cursor !== undefined && limit === undefined) return json(400, { error: "cursor requires limit" });
      const from = c.query.cursor === undefined ? 0 : Number(/^c(\d+)$/.exec(c.query.cursor)?.[1] ?? NaN);
      if (!Number.isInteger(from)) return json(400, { error: "invalid or expired cursor" });
      const all = [...f.apps.values()].filter((a) => a.orgSlug === t.orgSlug && (t.app === undefined || a.name === t.app));
      const page = limit === undefined ? all : all.slice(from, from + limit);
      const apps = page.map((a) => ({
        id: `app_${a.name}`,
        name: a.name,
        status: "pending",
        machine_count: a.machines.size,
        volume_count: a.volumes.size,
        organization: { name: t.orgName, slug: a.orgSlug },
        network: "default",
      }));
      const more = limit !== undefined && from + limit < all.length;
      return json(200, { apps, total_apps: all.length, ...(more ? { next_cursor: `c${from + (limit ?? 0)}` } : {}) });
    },
  },
  {
    method: "POST",
    pattern: /^\/apps$/,
    action: "create_app",
    handle: (f, c) => {
      const key = c.headers["idempotency-key"];
      const replay = key === undefined ? undefined : f.idempotency.get(key);
      if (replay) return json(201, replay);
      const { name, org_slug: org } = c.body ?? {};
      if (typeof name !== "string" || typeof org !== "string") return json(400, { error: "name and org_slug are required" });
      const t = f.tokens.get(c.headers.authorization ?? "") as FakeToken;
      if (org !== t.orgSlug) return json(403, { error: "unauthorized for organization" });
      if (!/^[a-z0-9-]+$/.test(name)) return json(422, { error: "invalid app name", status: "unknown" });
      if (f.apps.has(name)) return json(422, { error: "Name has already been taken", status: "name_taken" });
      f.addApp(name, org);
      if (f.newAppHiddenReads > 0) f.hiddenApps.set(name, f.newAppHiddenReads);
      // The real API answers an internal id here, not the name the spec promises (2026-12-18).
      const out = { id: `jg${String(f.apps.size).padStart(14, "0")}`, created_at: Date.now() };
      if (key !== undefined) f.idempotency.set(key, out);
      return json(201, out);
    },
  },
  {
    method: "GET",
    pattern: /^\/apps\/([^/]+)$/,
    action: "get_app",
    handle: (f, c) => {
      const app = servedApp(f, c.params[0] as string);
      if (!app) return json(404, { error: "app not found" });
      const slug = f.orgSlugAnswers.get(app.orgSlug) ?? app.orgSlug;
      return json(200, { id: `app_${app.name}`, name: app.name, status: "pending", organization: { name: "Personal", slug } });
    },
  },
  {
    method: "DELETE",
    pattern: /^\/apps\/([^/]+)$/,
    action: "delete_app",
    handle: (f, c) => {
      if (!f.apps.delete(c.params[0] as string)) return json(404, { error: "app not found" });
      return json(202, undefined);
    },
  },
  {
    method: "POST",
    pattern: /^\/apps\/([^/]+)\/secrets$/,
    action: "secrets",
    handle: (f, c) => {
      const app = f.apps.get(c.params[0] as string);
      if (!app) return json(404, { error: "app not found" });
      const values = c.body?.values;
      if (typeof values !== "object" || values === null) return json(400, { error: "values is required" });
      for (const [k, v] of Object.entries(values)) {
        if (!/^[A-Za-z0-9_]+$/.test(k) || (v !== null && typeof v !== "string")) return json(400, { error: `invalid secret ${k}` });
        // The spec says only that null deletes a secret: this API refuses to delete one the app does not have.
        if (v === null && !app.secrets.has(k)) return json(404, { error: `secret ${k} not found` });
      }
      for (const [k, v] of Object.entries(values)) {
        if (v === null) app.secrets.delete(k);
        else app.secrets.set(k, v as string);
      }
      app.secretsVersion += 1;
      return json(200, { secrets: [...app.secrets.keys()].map((name) => ({ name, digest: "d" })), version: app.secretsVersion });
    },
  },
  {
    method: "GET",
    pattern: /^\/apps\/([^/]+)\/secrets$/,
    action: "list_secrets",
    handle: (f, c) => {
      const app = f.apps.get(c.params[0] as string);
      if (!app) return json(404, { error: "app not found" });
      return json(200, { secrets: [...app.secrets.keys()].map((name) => ({ name, digest: "d", created_at: "2026-12-18T00:00:00Z" })) });
    },
  },
  {
    method: "POST",
    pattern: /^\/apps\/([^/]+)\/deploy_token$/,
    action: "deploy_token",
    handle: (f, c) => {
      const app = f.apps.get(c.params[0] as string);
      if (!app) return json(404, { error: "app not found" });
      const hours = /^(\d+)h$/.exec(String(c.body?.expiry ?? ""));
      if (!hours) return json(400, { error: "invalid expiry" });
      const value = `FlyV1 fm2_fake-deploy-token-${f.next()}`;
      const parent = f.tokens.get(c.headers.authorization ?? "") as FakeToken;
      f.addToken({ value, orgSlug: app.orgSlug, orgName: parent.orgName, app: app.name, expiresAt: Date.now() + Number(hours[1]) * 3600_000 });
      return json(200, { token: value });
    },
  },
  {
    method: "GET",
    pattern: /^\/apps\/([^/]+)\/volumes$/,
    action: "list_volumes",
    handle: (f, c) => {
      const app = servedApp(f, c.params[0] as string);
      return app ? json(200, [...app.volumes.values()]) : json(404, { error: "app not found" });
    },
  },
  {
    method: "POST",
    pattern: /^\/apps\/([^/]+)\/volumes$/,
    action: "create_volume",
    handle: (f, c) => {
      const app = servedApp(f, c.params[0] as string);
      if (!app) return json(404, { error: "app not found" });
      const b = c.body ?? {};
      if (typeof b.name !== "string" || !/^[a-z0-9_]{1,30}$/.test(b.name)) return json(400, { error: "invalid volume name" });
      if (!Number.isInteger(b.size_gb) || b.size_gb < 1 || b.size_gb > 500) return json(400, { error: "invalid size_gb" });
      if (!f.regions.some((r) => r.code === b.region)) return json(400, { error: "invalid region" });
      const v: FakeVolume = {
        id: `vol_${f.next().toString().padStart(16, "0")}`,
        name: b.name,
        region: b.region,
        size_gb: b.size_gb,
        encrypted: b.encrypted !== false,
        state: "created",
        attached_machine_id: null,
      };
      app.volumes.set(v.id, v);
      return json(200, v);
    },
  },
  {
    method: "DELETE",
    pattern: /^\/apps\/([^/]+)\/volumes\/([^/]+)$/,
    action: "delete_volume",
    handle: (f, c) => {
      const app = f.apps.get(c.params[0] as string);
      const v = app?.volumes.get(c.params[1] as string);
      if (!app || !v) return json(404, { error: "volume not found" });
      if (v.attached_machine_id && f.findMachine(app.name, v.attached_machine_id)) return json(412, { error: "volume is attached to a machine" });
      app.volumes.delete(v.id);
      return json(200, { ...v, state: "destroyed" });
    },
  },
  {
    method: "GET",
    pattern: /^\/apps\/([^/]+)\/machines$/,
    action: "list_machines",
    handle: (f, c) => {
      const app = f.apps.get(c.params[0] as string);
      return app ? json(200, [...app.machines.values()].map((m) => f.machineJson(m))) : json(404, { error: "app not found" });
    },
  },
  {
    method: "POST",
    pattern: /^\/apps\/([^/]+)\/machines$/,
    action: "create_machine",
    handle: (f, c) => {
      const app = f.apps.get(c.params[0] as string);
      if (!app) return json(404, { error: "app not found" });
      const b = c.body ?? {};
      if (typeof b.config?.image !== "string") return json(400, { error: "config.image is required" });
      const region = b.region ?? "iad";
      for (const mount of b.config.mounts ?? []) {
        const v = app.volumes.get(mount.volume);
        if (!v) return json(400, { error: "volume not found" });
        if (v.region !== region) return json(400, { error: "volume is in another region" });
        if (v.attached_machine_id && f.findMachine(app.name, v.attached_machine_id)) return json(400, { error: "volume is attached" });
      }
      const m = f.addMachine(app, { state: b.skip_launch ? "stopped" : "created", region, config: b.config, name: b.name });
      for (const mount of b.config.mounts ?? []) (app.volumes.get(mount.volume) as FakeVolume).attached_machine_id = m.id;
      if (b.min_secrets_version !== undefined) m.minSecretsVersion = b.min_secrets_version;
      if (!b.skip_launch) f.boot(m);
      return json(200, f.machineJson(m));
    },
  },
  {
    method: "GET",
    pattern: new RegExp(`^${M}$`),
    action: "get_machine",
    handle: (f, c) => withMachine(f, c, (m) => json(200, f.machineJson(m)), true),
  },
  {
    method: "POST",
    pattern: new RegExp(`^${M}$`),
    action: "update",
    handle: (f, c) =>
      withMachine(f, c, (m) => {
        const denied = leaseDenied(m, c);
        if (denied) return denied;
        const b = c.body ?? {};
        if (typeof b.config?.image !== "string") return json(400, { error: "config.image is required" });
        if (b.current_version !== undefined && b.current_version !== m.version) return json(409, { error: "machine version has changed" });
        const wasRunning = !DOWN.includes(m.state);
        f.cancelTimers(m);
        m.config = b.config;
        m.version = f.ulid();
        if (b.min_secrets_version !== undefined) m.minSecretsVersion = b.min_secrets_version;
        if (b.skip_launch || !wasRunning) {
          f.transition(m, "updating", { type: "update", source: "user" });
          f.later(m, 1000, () => f.transition(m, "stopped"));
        } else {
          f.transition(m, "replacing", { type: "update", source: "user" });
          f.later(m, m.boot.bootMs, () => f.transition(m, "started", { type: "start", source: "flyd" }));
        }
        return json(200, f.machineJson(m));
      }),
  },
  {
    method: "DELETE",
    pattern: new RegExp(`^${M}$`),
    action: "delete_machine",
    handle: (f, c) =>
      withMachine(f, c, (m) => {
        const denied = leaseDenied(m, c);
        if (denied) return denied;
        if (!DOWN.includes(m.state) && c.query.force !== "true") return json(412, { error: "machine is not stopped" });
        f.cancelTimers(m);
        f.transition(m, "destroying", { type: "destroy", source: "user" });
        f.later(m, 500, () => f.transition(m, "destroyed"));
        return json(200, { ok: true });
      }),
  },
  {
    method: "POST",
    pattern: new RegExp(`^${M}/start$`),
    action: "start",
    handle: (f, c) =>
      withMachine(f, c, (m) => {
        const denied = leaseDenied(m, c);
        if (denied) return denied;
        const previous = m.state;
        if (DOWN.includes(m.state)) f.boot(m);
        return json(200, { previous_state: previous, migrated: false, new_host: "" });
      }),
  },
  {
    method: "POST",
    pattern: new RegExp(`^${M}/stop$`),
    action: "stop",
    handle: (f, c) =>
      withMachine(f, c, (m) => {
        const denied = leaseDenied(m, c);
        if (denied) return denied;
        const b = c.body ?? {};
        if (b.signal !== undefined && !SIGNALS.includes(b.signal)) return json(400, { error: "invalid signal" });
        const timeout = /^(\d+)s$/.exec(String(b.timeout ?? "5s"));
        if (!timeout) return json(400, { error: "invalid timeout" });
        if (m.state === "started" || m.state === "starting") f.halt(m, Number(timeout[1]));
        return json(200, { ok: true });
      }),
  },
  {
    method: "GET",
    pattern: new RegExp(`^${M}/wait$`),
    action: "wait",
    handle: (f, c) =>
      withMachine(
        f,
        c,
        (m) => {
          const timeout = Number(c.query.timeout ?? "60");
          if (!Number.isInteger(timeout) || timeout < 1 || timeout > 60) return json(400, { error: "timeout must be 1-60 seconds" });
          const requested = (c.query.state ?? "started").split(",");
          if (!requested.every((s) => WAIT_STATES.includes(s))) return json(400, { error: "invalid state" });
          if (requested.includes("stopped") && c.query.version === undefined) return json(400, { error: "version is required to wait for stopped" });
          if (c.query.version !== undefined && c.query.version !== m.version) return json(400, { error: "machine version mismatch" });
          const states = requested.flatMap((s) => (s === "settled" ? SETTLED : [s]));
          if (states.includes(m.state)) return json(200, { ok: true, state: m.state, version: m.version, event_id: m.events.at(-1)?.id });
          return f.addWaiter(m, states, timeout);
        },
        true,
      ),
  },
  {
    method: "GET",
    pattern: new RegExp(`^${M}/events$`),
    action: "list_events",
    handle: (f, c) =>
      withMachine(f, c, (m) => {
        const limit = Math.min(50, Number(c.query.limit ?? "20"));
        return json(200, m.events.slice(-limit).reverse().map(eventJson));
      }),
  },
  {
    method: "POST",
    pattern: new RegExp(`^${M}/lease$`),
    action: "lease",
    handle: (f, c) =>
      withMachine(f, c, (m) => {
        if (f.leaseChanges > 0) {
          f.leaseChanges--;
          return json(412, { status: "error", message: "the machine or its lease changed during acquisition" });
        }
        const now = Date.now();
        const held = m.lease !== undefined && m.lease.expiresAt > now;
        const nonce = c.headers["fly-machine-lease-nonce"];
        if (held && nonce !== m.lease?.nonce) return json(409, { status: "error", message: "lease currently held by another client" });
        const ttl = Number(c.body?.ttl ?? c.query.ttl ?? 60);
        m.lease = { nonce: nonce && held ? nonce : `nonce-${f.next()}`, expiresAt: now + ttl * 1000 };
        const data = { nonce: m.lease.nonce, expires_at: Math.floor(m.lease.expiresAt / 1000), owner: "owner@example.invalid", description: "", version: m.version };
        return json(201, { status: "success", data });
      }),
  },
  {
    method: "DELETE",
    pattern: new RegExp(`^${M}/lease$`),
    action: "release_lease",
    handle: (f, c) =>
      withMachine(f, c, (m) => {
        if (m.lease === undefined || m.lease.expiresAt <= Date.now()) return json(404, { status: "error", message: "no lease" });
        if (c.headers["fly-machine-lease-nonce"] !== m.lease.nonce) return json(403, { status: "error", message: "nonce mismatch" });
        m.lease = undefined;
        return json(200, { status: "success", data: { ok: true } });
      }),
  },
];

/** The app, unless it is new and Fly does not serve it yet (each read counts). */
function servedApp(f: FakeFly, name: string): FakeApp | undefined {
  const hidden = f.hiddenApps.get(name) ?? 0;
  if (hidden > 0) {
    f.hiddenApps.set(name, hidden - 1);
    return undefined;
  }
  return f.apps.get(name);
}

function withMachine(f: FakeFly, c: Ctx, fn: (m: FakeMachine) => Response | Promise<Response>, includeDestroyed = false): Response | Promise<Response> {
  const m = f.apps.get(c.params[0] as string)?.machines.get(c.params[1] as string);
  if (!m || (!includeDestroyed && m.state === "destroyed")) return json(404, { error: "machine not found" });
  return fn(m);
}

/** A held lease blocks other clients' mutations; the holder passes its nonce. */
function leaseDenied(m: FakeMachine, c: Ctx): Response | undefined {
  if (m.lease === undefined || m.lease.expiresAt <= Date.now()) return undefined;
  if (c.headers["fly-machine-lease-nonce"] === m.lease.nonce) return undefined;
  return json(409, { error: "machine is leased by another client" });
}

function eventJson(e: FakeEvent): Json {
  return { id: e.id, type: e.type, status: e.status, source: e.source, timestamp: e.timestamp, ...(e.request ? { request: e.request } : {}) };
}

export function json(status: number, body: unknown, headers: Record<string, string> = {}): Response {
  const text = body === undefined ? null : JSON.stringify(body);
  return new Response(text, { status, headers: { "content-type": "application/json", ...headers } });
}

function hang(signal: AbortSignal | null | undefined): Promise<Response> {
  return new Promise((_, reject) => {
    signal?.addEventListener("abort", () => reject(new DOMException("The operation was aborted.", "AbortError")));
  });
}
