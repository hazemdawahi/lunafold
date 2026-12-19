import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULTS, FLY_PAID_PLAN_REASON, flySizeOptions, ProviderError, type Plan } from "../src/contracts.ts";
import { CAPACITY_FIX } from "../src/errors.ts";
import { FlyProvider } from "../src/fly/provider.ts";
import { drive, elapsed, T0, useFakeTime } from "./helpers/drive.ts";
import { FakeFly, SMALL_GUEST, type Boot } from "./helpers/fake-fly.ts";

const TOKEN = "FlyV1 fm2_fake-router-token";

function world(opts: { state?: string; region?: string; plan?: Plan; boot?: Boot; stopMs?: number; guest?: Record<string, unknown> } = {}) {
  const fake = new FakeFly();
  fake.addToken({ value: TOKEN, orgSlug: "personal", orgName: "Personal" });
  const app = fake.addApp("lunafold-abc123");
  const config = { image: "ghcr.io/hazemdawahi/lunafold-machine:0.1.0@sha256:" + "a".repeat(64), guest: opts.guest ?? { ...SMALL_GUEST }, env: { LUNAFOLD_PROVIDER: "fly" } };
  const m = fake.addMachine(app, {
    state: opts.state ?? "stopped",
    region: opts.region ?? "iad",
    config,
    ...(opts.boot ? { boot: opts.boot } : {}),
    ...(opts.stopMs !== undefined ? { stopMs: opts.stopMs } : {}),
  });
  const provider = new FlyProvider({ token: TOKEN, app: app.name, machineId: m.id, plan: opts.plan ?? "paid", fetch: fake.fetch });
  return { fake, app, m, provider };
}

function actions(fake: FakeFly): string[] {
  return fake.requests.map((r) => r.action);
}

async function failure(p: Promise<unknown>): Promise<ProviderError> {
  const err = await drive(p).then(
    () => undefined,
    (e: unknown) => e,
  );
  expect(err).toBeInstanceOf(ProviderError);
  return err as ProviderError;
}

beforeEach(useFakeTime);
afterEach(() => {
  vi.useRealTimers();
});

describe("status", () => {
  const table: [string, string][] = [
    ["created", "stopped"],
    ["stopped", "stopped"],
    ["suspended", "stopped"],
    ["archived", "stopped"],
    ["creating", "starting"],
    ["pending", "starting"],
    ["starting", "starting"],
    ["restarting", "starting"],
    ["updating", "starting"],
    ["replacing", "starting"],
    ["migrating", "starting"],
    ["started", "started"],
    ["stopping", "stopping"],
    ["suspending", "stopping"],
    ["failed", "failed"],
    ["launch_failed", "failed"],
    ["destroying", "destroyed"],
    ["destroyed", "destroyed"],
    ["replaced", "starting"],
    ["migrated", "starting"],
    ["something_new", "unknown"],
  ];
  it.each(table)("maps Fly state %s to %s (machine.md §3.2)", async (flyState, state) => {
    const { provider } = world({ state: flyState });
    const s = await drive(provider.status());
    expect(s.state).toBe(state);
    expect(s.providerState).toBe(flyState);
  });

  it("reports region, size priced for the region, image, updatedAt and no exit", async () => {
    const { provider, m } = world({ region: "lhr" });
    const s = await drive(provider.status());
    expect(s).toEqual({
      state: "stopped",
      providerState: "stopped",
      region: "lhr",
      size: flySizeOptions(1.135, "paid")[0],
      image: m.config.image,
      updatedAt: T0,
      lastExit: null,
    });
    expect(s.size?.pricePerHourUsd).toBe(0.0401);
    expect(s.size?.pricePerMonthUsd).toBe(28.82);
  });

  it("reports size null for a guest outside the size table", async () => {
    const { provider } = world({ guest: { cpu_kind: "shared", cpus: 1, memory_mb: 256 } });
    expect((await drive(provider.status())).size).toBeNull();
  });

  it("uses the time of the answer when Fly sends the zero updated_at (host unreachable)", async () => {
    const { provider, fake } = world();
    fake.hostUnreachable = true;
    vi.advanceTimersByTime(5000);
    expect((await drive(provider.status())).updatedAt).toBe(T0 + 5000);
  });

  it("takes lastExit from GET …/events?limit=20 and reuses it while no new event arrives", async () => {
    const { provider, fake, m } = world();
    fake.exit(m, 137, true);
    const exitAt = Date.now();
    vi.advanceTimersByTime(1000);
    for (let i = 0; i < 5; i++) fake.event(m, "metadata_update", "stopped", "user");
    const first = await drive(provider.status());
    expect(first.lastExit).toEqual({ exitCode: 137, oomKilled: true, at: exitAt });
    expect(fake.calls("list_events").map((r) => r.query)).toEqual([{ limit: "20" }]);

    await drive(provider.status());
    expect(fake.calls("list_events")).toHaveLength(1);

    fake.event(m, "metadata_update", "stopped", "user");
    const third = await drive(provider.status());
    expect(fake.calls("list_events")).toHaveLength(2);
    expect(third.lastExit?.exitCode).toBe(137);
  });

  it("takes lastExit from the machine's own newest events without listing events", async () => {
    const { provider, fake, m } = world();
    fake.exit(m, 0);
    fake.exit(m, 2);
    const s = await drive(provider.status());
    expect(s.lastExit).toMatchObject({ exitCode: 2, oomKilled: false });
    expect(fake.calls("list_events")).toHaveLength(0);
  });

  it("reads a missing exit_code as 0 and prefers request.MonitorEvent.exit_event", async () => {
    const { provider, fake, m } = world();
    fake.event(m, "exit", "stopped", "flyd", { exit_event: { exit_code: 9 }, MonitorEvent: { exit_event: { oom_killed: false } } });
    expect((await drive(provider.status())).lastExit).toMatchObject({ exitCode: 0, oomKilled: false });
  });

  it("caches the region for sizes()", async () => {
    const { provider, fake } = world({ region: "nrt" });
    await drive(provider.status());
    const before = fake.requests.length;
    const sizes = await drive(provider.sizes());
    expect(fake.requests.length).toBe(before);
    expect(sizes).toEqual(flySizeOptions(1.308, "paid"));
  });
});

describe("failure codes (machine.md §3.4)", () => {
  it("401 and 403 are provider_auth_failed and never echo the token", async () => {
    const { provider, fake } = world();
    fake.inject("get_machine", { status: 401, body: { error: "unauthorized" } });
    const e401 = await failure(provider.status());
    expect(e401.code).toBe("provider_auth_failed");
    expect(e401.retryable).toBe(false);
    expect(e401.message).not.toContain("fm2_");
    fake.inject("get_machine", { status: 403, body: { error: "forbidden" } });
    expect((await failure(provider.status())).code).toBe("provider_auth_failed");
  });

  it("an unknown token is provider_auth_failed", async () => {
    const { fake, app, m } = world();
    const p = new FlyProvider({ token: "FlyV1 fm2_fake-unknown", app: app.name, machineId: m.id, fetch: fake.fetch });
    const err = await failure(p.status());
    expect(err.code).toBe("provider_auth_failed");
    expect(err.providerStatus).toBe(401);
  });

  it("an expired deploy token is provider_auth_failed with the fix", async () => {
    const { fake, app, m } = world();
    const token = "FlyV1 fm2_fake-expiring";
    fake.addToken({ value: token, orgSlug: "personal", orgName: "Personal", app: app.name, expiresAt: T0 + 3600_000 });
    const p = new FlyProvider({ token, app: app.name, machineId: m.id, fetch: fake.fetch });
    await drive(p.status());
    vi.advanceTimersByTime(3600_000);
    const err = await failure(p.status());
    expect(err.code).toBe("provider_auth_failed");
    expect(err.message).toMatch(/expired or been revoked/);
    expect(err.message).toContain("lunafold setup");
  });

  it("a token for another app is provider_auth_failed", async () => {
    const { fake, app, m } = world();
    fake.addToken({ value: "FlyV1 fm2_fake-other-app", orgSlug: "personal", orgName: "Personal", app: "lunafold-zzz999" });
    const p = new FlyProvider({ token: "FlyV1 fm2_fake-other-app", app: app.name, machineId: m.id, fetch: fake.fetch });
    expect((await failure(p.status())).code).toBe("provider_auth_failed");
  });

  it("no token: provider_auth_failed without a request", async () => {
    const { fake, app, m } = world();
    const p = new FlyProvider({ app: app.name, machineId: m.id, fetch: fake.fetch });
    expect((await failure(p.status())).code).toBe("provider_auth_failed");
    expect(fake.requests).toHaveLength(0);
  });

  it("no machine configured: machine_not_found without a request", async () => {
    const { fake, app } = world();
    const p = new FlyProvider({ token: TOKEN, app: app.name, fetch: fake.fetch });
    for (const call of [() => p.status(), () => p.start(), () => p.stop(), () => p.resize("small"), () => p.sizes()]) {
      expect((await failure(call())).code).toBe("machine_not_found");
    }
    expect(fake.requests).toHaveLength(0);
  });

  it("404 for the machine is machine_not_found", async () => {
    const { fake, app } = world();
    const p = new FlyProvider({ token: TOKEN, app: app.name, machineId: "148e000000dead", fetch: fake.fetch });
    const err = await failure(p.status());
    expect(err.code).toBe("machine_not_found");
    expect(err.retryable).toBe(false);
  });

  it("429 is provider_rate_limited with Retry-After", async () => {
    const { provider, fake } = world();
    fake.inject("get_machine", { status: 429, body: { error: "slow down" }, headers: { "retry-after": "3" } });
    const err = await failure(provider.status());
    expect(err.code).toBe("provider_rate_limited");
    expect(err.retryAfterMs).toBe(3000);
    expect(err.retryable).toBe(true);
  });

  it("5xx and network errors are provider_unavailable", async () => {
    const { provider, fake } = world();
    fake.inject("get_machine", { status: 502, body: { error: "bad gateway" } });
    const e5xx = await failure(provider.status());
    expect(e5xx.code).toBe("provider_unavailable");
    expect(e5xx.providerStatus).toBe(502);
    fake.inject("get_machine", { network: true });
    expect((await failure(provider.status())).code).toBe("provider_unavailable");
  });

  it("anything else is provider_error, including malformed answers", async () => {
    const { provider, fake } = world();
    fake.inject("get_machine", { status: 418, body: { error: "teapot" } });
    expect((await failure(provider.status())).code).toBe("provider_error");
    fake.inject("get_machine", { status: 200, body: { id: 1 } });
    expect((await failure(provider.status())).code).toBe("provider_error");
    fake.inject("get_machine", { status: 200, body: { id: "x", state: "started", events: "nope" } });
    expect((await failure(provider.status())).code).toBe("provider_error");
    fake.inject("list_events", { status: 200, body: { not: "a list" } });
    expect((await failure(provider.status())).code).toBe("provider_error");
  });

  it("capacity statuses are machine_insufficient_capacity with the fix (CR-38)", async () => {
    const answers = [
      { status: 412, body: { error: "no room", status: "insufficient_capacity" } },
      { status: 500, body: { error: "volume host full", status: "volume_placement_capacity" } },
      { status: 409, body: { error: "aborted: insufficient memory available to fulfill request" } },
      { status: 409, body: { error: "could not reserve resource for machine: no capacity" } },
    ];
    for (const answer of answers) {
      const { provider, fake } = world();
      fake.inject("start", answer);
      const err = await failure(provider.start());
      expect(err.code).toBe("machine_insufficient_capacity");
      expect(err.retryable).toBe(true);
      expect(err.message).toContain(CAPACITY_FIX);
    }
  });

  it("a lease held by someone else is machine_lease_conflict", async () => {
    const { provider, m } = world();
    m.lease = { nonce: "someone-else", expiresAt: T0 + 60_000 };
    const err = await failure(provider.start());
    expect(err.code).toBe("machine_lease_conflict");
    expect(err.retryable).toBe(true);
  });

  it("a lease answer 412 (the machine or its lease changed during acquisition) is machine_lease_conflict, like 409", async () => {
    const { provider, fake } = world();
    fake.leaseChanges = 1;
    const err = await failure(provider.resize("medium"));
    expect(err.code).toBe("machine_lease_conflict");
    expect(err.retryable).toBe(true);
    expect(err.providerStatus).toBe(412);
    expect(fake.calls("update")).toHaveLength(0);
    await drive(provider.resize("medium"));
    expect(fake.calls("update")).toHaveLength(1);
  });

  it("a lease held by someone else stops a stop too, without a retry", async () => {
    const { provider, fake, m } = world({ state: "started" });
    m.lease = { nonce: "someone-else", expiresAt: T0 + 60_000 };
    expect((await failure(provider.stop())).code).toBe("machine_lease_conflict");
    expect(fake.calls("stop")).toHaveLength(1);
    expect(m.state).toBe("started");
  });

  it("a token revoked during a start fails at once instead of retrying until the deadline", async () => {
    const { provider, fake } = world();
    fake.inject("start", { status: 401, body: { error: "token revoked" } });
    const err = await failure(provider.start());
    expect(err.code).toBe("provider_auth_failed");
    expect(fake.calls("start")).toHaveLength(1);
    expect(elapsed()).toBe(0);
  });

  it("no capacity while resizing is machine_insufficient_capacity and the lease is released", async () => {
    const { provider, fake, m } = world();
    fake.inject("update", { status: 412, body: { error: "no room on the volume's host", status: "volume_placement_capacity" } });
    const err = await failure(provider.resize("large"));
    expect(err.code).toBe("machine_insufficient_capacity");
    expect(err.message).toContain(CAPACITY_FIX);
    expect(fake.calls("release_lease")).toHaveLength(1);
    expect(m.lease).toBeUndefined();
  });

  it("a lease answer without a nonce is provider_error and nothing is updated", async () => {
    const { provider, fake } = world();
    fake.inject("lease", { status: 201, body: { status: "success", data: { expires_at: 1 } } });
    expect((await failure(provider.resize("medium"))).code).toBe("provider_error");
    expect(fake.calls("update")).toHaveLength(0);
  });
});

describe("start", () => {
  it("starts a stopped machine: GET, POST start, wait?state=started&timeout=60", async () => {
    const { provider, fake, m } = world();
    await drive(provider.start());
    expect(actions(fake)).toEqual(["get_machine", "start", "wait"]);
    expect(fake.calls("wait")[0]?.query).toEqual({ state: "started", timeout: "60" });
    expect(m.state).toBe("started");
    expect(elapsed()).toBe(2000);
  });

  it("is idempotent: an already started machine needs only the status read", async () => {
    const { provider, fake } = world({ state: "started" });
    await drive(provider.start());
    expect(actions(fake)).toEqual(["get_machine"]);
  });

  it("waits for a machine someone else is starting without asking again", async () => {
    const { provider, fake, m } = world();
    fake.boot(m);
    await drive(provider.start());
    expect(fake.calls("start")).toHaveLength(0);
    expect(m.state).toBe("started");
  });

  it("waits for a stopping machine to stop (with its version) before starting it", async () => {
    const { provider, fake, m } = world({ state: "started" });
    fake.halt(m, 30);
    await drive(provider.start());
    expect(fake.calls("wait")[0]?.query).toEqual({ state: "stopped", version: m.version, timeout: "60" });
    expect(actions(fake)).toEqual(["get_machine", "wait", "get_machine", "start", "wait"]);
    expect(m.state).toBe("started");
  });

  it("repeats the wait until machineStartTimeoutMs for a slow boot", async () => {
    const { provider, fake } = world({ boot: { bootMs: 75_000, outcome: "run" } });
    await drive(provider.start());
    expect(fake.calls("wait").map((r) => r.query.timeout)).toEqual(["60", "30"]);
    expect(fake.calls("start")).toHaveLength(1);
    expect(elapsed()).toBe(75_000);
  });

  it("gives up with machine_start_timeout after machineStartTimeoutMs", async () => {
    const { provider, fake } = world({ boot: { bootMs: 1000, outcome: "hang" } });
    const err = await failure(provider.start());
    expect(err.code).toBe("machine_start_timeout");
    expect(err.retryable).toBe(true);
    expect(elapsed()).toBe(DEFAULTS.machineStartTimeoutMs);
    expect(fake.calls("wait").map((r) => r.query.timeout)).toEqual(["60", "30"]);
  });

  it("takes a 4xx wait answer whose error starts with deadline_exceeded for a wait timeout, like 408", async () => {
    const { provider, fake } = world({ boot: { bootMs: 75_000, outcome: "run" } });
    fake.waitTimeoutStatus = 400;
    await drive(provider.start());
    expect(fake.calls("wait").map((r) => r.query.timeout)).toEqual(["60", "30"]);
    expect(elapsed()).toBe(75_000);
  });

  it("fails on any other 400 from wait", async () => {
    const { provider, fake } = world();
    fake.inject("wait", { status: 400, body: { error: "machine version mismatch" } });
    expect((await failure(provider.start())).code).toBe("provider_error");
  });

  it("abandons a hung connection at the deadline", async () => {
    const { provider, fake } = world();
    fake.inject("wait", { hang: true });
    const err = await failure(provider.start());
    expect(err.code).toBe("machine_start_timeout");
    expect(elapsed()).toBe(DEFAULTS.machineStartTimeoutMs);
  });

  it("reports machine_crashed when the machine exits non-zero before it is started", async () => {
    const { provider } = world({ boot: { bootMs: 1000, outcome: "boot-crash", exitCode: 1 } });
    const err = await failure(provider.start());
    expect(err.code).toBe("machine_crashed");
    expect(err.message).toContain("code 1");
  });

  it("reports machine_crashed for an out-of-memory exit", async () => {
    const { provider } = world({ boot: { bootMs: 1000, outcome: "boot-crash", exitCode: 137, oomKilled: true } });
    const err = await failure(provider.start());
    expect(err.code).toBe("machine_crashed");
    expect(err.message).toContain("out of memory");
  });

  it("ignores exits from before the start request", async () => {
    const { provider, fake, m } = world();
    fake.exit(m, 1);
    await drive(provider.start());
    expect(m.state).toBe("started");
  });

  it("reports a failed launch as provider_error", async () => {
    const { provider } = world({ boot: { bootMs: 1000, outcome: "fail" } });
    const err = await failure(provider.start());
    expect(err.code).toBe("provider_error");
    expect(err.message).toContain("failed");
  });

  it("refuses a destroyed machine with machine_not_found", async () => {
    const { provider } = world({ state: "destroyed" });
    expect((await failure(provider.start())).code).toBe("machine_not_found");
  });

  it("retries transient API errors within the deadline", async () => {
    const { provider, fake, m } = world();
    fake.inject("get_machine", { status: 503, body: { error: "unavailable" } });
    await drive(provider.start());
    expect(m.state).toBe("started");
    expect(elapsed()).toBe(1000 + 2000);
  });

  it("reports provider_unavailable when the API is down for the whole deadline", async () => {
    const { provider, fake } = world();
    fake.inject("get_machine", { network: true }, 1000);
    const err = await failure(provider.start());
    expect(err.code).toBe("provider_unavailable");
    expect(elapsed()).toBe(DEFAULTS.machineStartTimeoutMs);
  });

  it("honours Retry-After on 429 and then starts", async () => {
    const { provider, fake, m } = world();
    fake.inject("start", { status: 429, headers: { "retry-after": "2" } });
    await drive(provider.start());
    expect(m.state).toBe("started");
    const starts = fake.calls("start");
    expect(starts).toHaveLength(2);
    expect((starts[1]?.at ?? 0) - (starts[0]?.at ?? 0)).toBeGreaterThanOrEqual(2000);
    expect(fake.rateLimitViolations).toHaveLength(0);
  });

  it("shares one start between concurrent callers", async () => {
    const { provider, fake } = world();
    const a = provider.start();
    const b = provider.start();
    expect(b).toBe(a);
    await drive(Promise.all([a, b]));
    expect(fake.calls("start")).toHaveLength(1);
  });

  it("runs start, stop and start in the order asked", async () => {
    const { provider, fake, m } = world();
    await drive(Promise.all([provider.start(), provider.stop(), provider.start()]));
    expect(fake.requests.filter((r) => r.method === "POST").map((r) => r.action)).toEqual(["start", "stop", "start"]);
    expect(m.state).toBe("started");
  });
});

describe("stop", () => {
  it("sends SIGTERM with machineStopTimeoutS and waits with the machine version", async () => {
    const { provider, fake, m } = world({ state: "started" });
    const version = m.version;
    await drive(provider.stop());
    expect(actions(fake)).toEqual(["get_machine", "stop", "wait"]);
    expect(fake.calls("stop")[0]?.body).toEqual({ signal: "SIGTERM", timeout: "30s" });
    expect(fake.calls("wait")[0]?.query).toEqual({ state: "stopped", version, timeout: "60" });
    expect(m.state).toBe("stopped");
    expect(elapsed()).toBe(3000);
  });

  it("passes a custom timeout", async () => {
    const { provider, fake } = world({ state: "started" });
    await drive(provider.stop({ timeoutS: 120 }));
    expect(fake.calls("stop")[0]?.body).toEqual({ signal: "SIGTERM", timeout: "120s" });
  });

  it("rejects a timeout outside 1..300 s without a request", async () => {
    const { provider, fake } = world({ state: "started" });
    for (const timeoutS of [0, 301, 1.5, Number.NaN]) {
      await expect(provider.stop({ timeoutS })).rejects.toBeInstanceOf(RangeError);
    }
    expect(fake.requests).toHaveLength(0);
  });

  it("is idempotent for stopped, failed and destroyed machines", async () => {
    for (const state of ["stopped", "created", "suspended", "failed", "destroyed"]) {
      const { provider, fake } = world({ state });
      await drive(provider.stop());
      expect(actions(fake)).toEqual(["get_machine"]);
    }
  });

  it("waits for a stopping machine without asking again", async () => {
    const { provider, fake, m } = world({ state: "started" });
    fake.halt(m, 30);
    await drive(provider.stop());
    expect(fake.calls("stop")).toHaveLength(0);
    expect(m.state).toBe("stopped");
  });

  it("lets a starting machine start, then stops it", async () => {
    const { provider, fake, m } = world();
    fake.boot(m);
    await drive(provider.stop());
    expect(actions(fake)).toEqual(["get_machine", "wait", "get_machine", "stop", "wait"]);
    expect(m.state).toBe("stopped");
  });

  it("reports provider_error when the machine does not stop in time", async () => {
    const { provider, fake } = world({ state: "started" });
    fake.inject("stop", { status: 200, body: { ok: true } });
    const err = await failure(provider.stop());
    expect(err.code).toBe("provider_error");
    expect(elapsed()).toBe((DEFAULTS.machineStopTimeoutS + DEFAULTS.flyWaitTimeoutS) * 1000);
  });

  it("shares one stop between concurrent callers", async () => {
    const { provider, fake } = world({ state: "started" });
    await drive(Promise.all([provider.stop(), provider.stop()]));
    expect(fake.calls("stop")).toHaveLength(1);
  });
});

describe("resize", () => {
  it("leases, reads fresh, replaces config.guest with the nonce, releases, and waits for the new version", async () => {
    const { provider, fake, m } = world();
    const before = structuredClone(m.config);
    const oldVersion = m.version;
    await drive(provider.resize("medium"));
    expect(actions(fake)).toEqual(["lease", "get_machine", "update", "release_lease", "wait"]);
    expect(fake.calls("lease")[0]?.body).toEqual({ ttl: 60 });
    const nonce = fake.calls("update")[0]?.headers["fly-machine-lease-nonce"];
    expect(nonce).toMatch(/^nonce-/);
    expect(fake.calls("release_lease")[0]?.headers["fly-machine-lease-nonce"]).toBe(nonce);
    expect(fake.calls("update")[0]?.body).toEqual({
      config: { ...before, guest: { cpu_kind: "performance", cpus: 2, memory_mb: 4096 } },
      current_version: oldVersion,
      skip_launch: true,
    });
    expect(fake.calls("wait")[0]?.query).toEqual({ state: "stopped", version: m.version, timeout: "60" });
    expect(m.version).not.toBe(oldVersion);
    expect(m.state).toBe("stopped");
    expect(m.lease).toBeUndefined();
    expect((await drive(provider.status())).size?.id).toBe("medium");
  });

  it("does nothing but read when the size is already right", async () => {
    const { provider, fake } = world();
    await drive(provider.resize("small"));
    expect(actions(fake)).toEqual(["lease", "get_machine", "release_lease"]);
  });

  it("refuses a running machine with invalid_state and releases the lease", async () => {
    const { provider, fake, m } = world({ state: "started" });
    const err = await failure(provider.resize("large"));
    expect(err.code).toBe("invalid_state");
    expect(actions(fake)).toEqual(["lease", "get_machine", "release_lease"]);
    expect(m.lease).toBeUndefined();
  });

  it("reports a held lease as machine_lease_conflict without updating", async () => {
    const { provider, fake, m } = world();
    m.lease = { nonce: "someone-else", expiresAt: T0 + 60_000 };
    expect((await failure(provider.resize("medium"))).code).toBe("machine_lease_conflict");
    expect(actions(fake)).toEqual(["lease"]);
  });

  it("reports a stale version as machine_lease_conflict and still releases the lease", async () => {
    const { provider, fake, m } = world();
    fake.inject("update", { status: 409, body: { error: "machine version has changed" } });
    expect((await failure(provider.resize("medium"))).code).toBe("machine_lease_conflict");
    expect(fake.calls("release_lease")).toHaveLength(1);
    expect(m.lease).toBeUndefined();
  });

  it("still releases the lease when the update fails", async () => {
    const { provider, fake, m } = world();
    fake.inject("update", { status: 500, body: { error: "boom" } });
    expect((await failure(provider.resize("medium"))).code).toBe("provider_unavailable");
    expect(m.lease).toBeUndefined();
  });

  it("refuses performance sizes on the Free plan and unknown sizes without a request", async () => {
    const { provider, fake } = world({ plan: "free" });
    const err = await failure(provider.resize("medium"));
    expect(err.code).toBe("invalid_state");
    expect(err.message).toContain(FLY_PAID_PLAN_REASON);
    await expect(provider.resize("huge" as never)).rejects.toBeInstanceOf(RangeError);
    expect(fake.requests).toHaveLength(0);
  });
});

describe("a machine whose host is unreachable (spec: config null, host_status not ok)", () => {
  const image = "ghcr.io/hazemdawahi/lunafold-machine:0.1.1@sha256:" + "b".repeat(64);

  it("reads its status without size or image", async () => {
    const { provider, fake } = world({ region: "lhr" });
    fake.hostUnreachable = true;
    const s = await drive(provider.status());
    expect([s.state, s.region, s.size, s.image]).toEqual(["stopped", "lhr", null, null]);
  });

  it("finds it without image or volume", async () => {
    const { provider, fake, m } = world();
    fake.hostUnreachable = true;
    expect(await drive(provider.findMachine())).toEqual({ machineId: m.id, region: "iad", image: null, volumeId: null, state: "stopped" });
  });

  it("starts it", async () => {
    const { provider, fake, m } = world();
    fake.hostUnreachable = true;
    await drive(provider.start());
    expect(m.state).toBe("started");
  });

  it("sends no update without its config (never null or incomplete_config): provider_unavailable, lease released", async () => {
    const updates = [(p: FlyProvider) => p.resize("medium"), (p: FlyProvider) => p.updateImage(image), (p: FlyProvider) => p.updateForSecrets(1, image)];
    for (const update of updates) {
      const { provider, fake, m } = world();
      fake.hostUnreachable = true;
      const err = await failure(update(provider));
      expect(err.code).toBe("provider_unavailable");
      expect(err.retryable).toBe(true);
      expect(err.message).toContain("host is not reachable");
      expect(fake.calls("update")).toHaveLength(0);
      expect(m.lease).toBeUndefined();
    }
  });
});

describe("sizes", () => {
  it("prices the §3.5 table for the machine's region", async () => {
    const { provider } = world({ region: "sjc" });
    const sizes = await drive(provider.sizes());
    expect(sizes).toEqual(flySizeOptions(1.192, "paid"));
    expect(sizes.map((s) => s.id)).toEqual(["small", "medium", "large"]);
  });

  it("marks performance sizes unavailable on the Free plan", async () => {
    const { provider } = world({ plan: "free" });
    const sizes = await drive(provider.sizes());
    expect(sizes.map((s) => [s.id, s.available, s.unavailableReason])).toEqual([
      ["small", true, null],
      ["medium", false, FLY_PAID_PLAN_REASON],
      ["large", false, FLY_PAID_PLAN_REASON],
    ]);
  });
});

describe("rate limits (machine.md §3.1)", () => {
  it("paces bursts so Fly never answers 429", async () => {
    const { provider, fake, m } = world();
    fake.exit(m, 0);
    await drive(Promise.all(Array.from({ length: 25 }, () => provider.status())));
    expect(fake.calls("get_machine")).toHaveLength(25);
    expect(fake.rateLimitViolations).toHaveLength(0);
    // 10 at once, then 5 a second.
    expect(elapsed()).toBe(3000);
  });

  it("paces each action at 1 request/s after a burst of 3", async () => {
    const { provider, fake } = world();
    for (let i = 0; i < 4; i++) {
      await drive(provider.start());
      await drive(provider.stop());
    }
    expect(fake.rateLimitViolations).toHaveLength(0);
    expect(fake.calls("start")).toHaveLength(4);
  });

  it("never waits for a token past a start's deadline when a status call's 429 blocked Get Machine", async () => {
    const { provider, fake, m } = world();
    fake.inject("get_machine", { status: 429, headers: { "retry-after": "200" } });
    await failure(provider.status());
    const err = await failure(provider.start());
    expect(err.code).toBe("provider_rate_limited");
    expect(elapsed()).toBe(DEFAULTS.machineStartTimeoutMs);
    expect(fake.calls("get_machine")).toHaveLength(1);
    expect(m.state).toBe("stopped");
  });

  it("never waits past a stop's deadline for an action still blocked by an earlier Retry-After", async () => {
    const { provider, fake, m } = world({ state: "started" });
    fake.inject("stop", { status: 429, headers: { "retry-after": "300" } });
    expect((await failure(provider.stop())).code).toBe("provider_error");
    const stopDeadlineMs = (DEFAULTS.machineStopTimeoutS + DEFAULTS.flyWaitTimeoutS) * 1000;
    expect(elapsed()).toBe(stopDeadlineMs);
    expect((await failure(provider.stop())).code).toBe("provider_error");
    expect(elapsed()).toBe(2 * stopDeadlineMs);
    expect(fake.calls("stop")).toHaveLength(1);
    expect(m.state).toBe("started");
  });

  it("sends no wait before an earlier Retry-After has passed and still ends a start at its deadline", async () => {
    const { provider, fake, m } = world({ state: "started" });
    fake.inject("wait", { status: 429, headers: { "retry-after": "300" } });
    expect((await failure(provider.stop())).code).toBe("provider_error");
    const from = elapsed();
    const err = await failure(provider.start());
    expect(err.code).toBe("machine_start_timeout");
    expect(elapsed() - from).toBe(DEFAULTS.machineStartTimeoutMs);
    expect(fake.calls("wait")).toHaveLength(1);
    expect(fake.rateLimitViolations).toHaveLength(0);
    // The machine did start meanwhile; the router's retry finds it started (start is idempotent).
    expect(m.state).toBe("started");
    await drive(provider.start());
    expect(fake.calls("start")).toHaveLength(1);
  });

  it("sends nothing to an action before Retry-After has passed", async () => {
    const { provider, fake } = world();
    fake.inject("get_machine", { status: 429, headers: { "retry-after": "3" } });
    await failure(provider.status());
    await drive(provider.status());
    const gets = fake.calls("get_machine");
    expect((gets[1]?.at ?? 0) - (gets[0]?.at ?? 0)).toBe(3000);
  });
});
