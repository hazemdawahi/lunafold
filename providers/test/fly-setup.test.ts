import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULTS, ProviderError, type Plan } from "../src/contracts.ts";
import { FlyProvider } from "../src/fly/provider.ts";
import { drive, elapsed, T0, useFakeTime } from "./helpers/drive.ts";
import { FakeFly } from "./helpers/fake-fly.ts";

const ORG_TOKEN = "FlyV1 fm2_fake-org-token";
const IMAGE = "ghcr.io/hazemdawahi/lunafold-machine:0.1.0@sha256:" + "b".repeat(64);
const ROUTER = "https://lunafold-router.example.workers.dev";
const MACHINE_TOKEN = "lf_fake_machine_token_0001";
const OAUTH = "sk-ant-oat01-fake-oauth-token";

function setupWorld(plan: Plan = "paid") {
  const fake = new FakeFly();
  fake.addToken({ value: ORG_TOKEN, orgSlug: "personal", orgName: "Personal" });
  const provider = new FlyProvider({ token: ORG_TOKEN, plan, fetch: fake.fetch });
  return { fake, provider };
}

async function failure(p: Promise<unknown>): Promise<ProviderError> {
  const err = await drive(p).then(
    () => undefined,
    (e: unknown) => e,
  );
  expect(err).toBeInstanceOf(ProviderError);
  return err as ProviderError;
}

async function appWithMachine(plan: Plan = "paid") {
  const w = setupWorld(plan);
  await drive(w.provider.createApp({ orgSlug: "personal", name: "lunafold-abc123" }));
  const { volumeId } = await drive(w.provider.createVolume({ region: "iad", sizeGb: plan === "free" ? 5 : 10 }));
  const { machineId } = await drive(
    w.provider.createMachine({ region: "iad", size: "small", image: IMAGE, env: { LUNAFOLD_ROUTER_URL: ROUTER }, volumeId }),
  );
  return { ...w, volumeId, machineId, m: w.fake.machine("lunafold-abc123", machineId) };
}

beforeEach(useFakeTime);
afterEach(() => {
  vi.useRealTimers();
});

describe("orgs", () => {
  it("reads the token's organizations from GET /tokens/current", async () => {
    const { provider, fake } = setupWorld();
    expect(await drive(provider.orgs())).toEqual([{ slug: "personal", name: "Personal" }]);
    expect(fake.requests[0]?.headers.authorization).toBe(ORG_TOKEN);
  });

  it("lists each organization once and skips malformed entries", async () => {
    const { provider, fake } = setupWorld();
    const tokens = [
      { org_slug: "personal", organization: "Personal" },
      { org_slug: "acme", organization: "Acme Inc" },
      { org_slug: "personal", organization: "Personal" },
      { token_id: "no-org" },
      "junk",
    ];
    fake.inject("tokens_current", { status: 200, body: { tokens } });
    expect(await drive(provider.orgs())).toEqual([
      { slug: "personal", name: "Personal" },
      { slug: "acme", name: "Acme Inc" },
    ]);
    fake.inject("tokens_current", { status: 200, body: { nope: true } });
    expect((await failure(provider.orgs())).code).toBe("provider_error");
  });

  it("leaves out entries limited to apps, so an app-scoped token has no organization", async () => {
    const { provider, fake } = setupWorld();
    fake.addToken({ value: "FlyV1 fm2_fake-app-scoped", orgSlug: "personal", orgName: "Personal", app: "lunafold-abc123" });
    const appScoped = new FlyProvider({ token: "FlyV1 fm2_fake-app-scoped", fetch: fake.fetch });
    expect(await drive(appScoped.orgs())).toEqual([]);
    const tokens = [
      { org_slug: "acme", organization: "Acme Inc", apps: ["lunafold-abc123"] },
      { org_slug: "personal", organization: "Personal", apps: [] },
    ];
    fake.inject("tokens_current", { status: 200, body: { tokens } });
    expect(await drive(provider.orgs())).toEqual([{ slug: "personal", name: "Personal" }]);
  });
});

describe("findApps", () => {
  it("lists the organization's lunafold- apps across pages", async () => {
    const { provider, fake } = setupWorld();
    fake.addApp("lunafold-first1", "personal");
    for (let i = 0; i < 5000; i++) fake.addApp(`other-app-${i}`, "personal");
    fake.addApp("lunafold-last99", "personal");
    fake.addApp("lunafold-theirs", "someone-else");
    expect(await drive(provider.findApps("personal"))).toEqual(["lunafold-first1", "lunafold-last99"]);
    expect(fake.calls("list_apps").map((r) => r.query)).toEqual([
      { org_slug: "personal", limit: "5000" },
      { org_slug: "personal", limit: "5000", cursor: "c5000" },
    ]);
  });

  it("refuses a repeated page cursor and a malformed answer", async () => {
    const { provider, fake } = setupWorld();
    fake.inject("list_apps", { status: 200, body: { apps: [{ name: "lunafold-loop01" }], next_cursor: "again" } }, 2);
    expect((await failure(provider.findApps("personal"))).code).toBe("provider_error");
    expect(fake.calls("list_apps")).toHaveLength(2);
    fake.inject("list_apps", { status: 200, body: { nope: true } });
    expect((await failure(provider.findApps("personal"))).code).toBe("provider_error");
  });

  it("needs an organization", async () => {
    const { provider, fake } = setupWorld();
    await expect(provider.findApps("")).rejects.toBeInstanceOf(TypeError);
    expect(fake.requests).toHaveLength(0);
  });
});

describe("regions", () => {
  it("offers the non-deprecated regions, nearest to Fly's answer first, without sending the token", async () => {
    const { provider, fake } = setupWorld();
    const regions = await drive(provider.regions());
    expect(regions.map((r) => r.code)).toEqual(["iad", "sjc", "lhr", "fra", "nrt", "sin"]);
    expect(regions.map((r) => r.priceMultiplier)).toEqual([1, 1.192, 1.135, 1.154, 1.308, 1.269]);
    expect(regions[0]).toEqual({ code: "iad", name: "Ashburn, Virginia (US)", priceMultiplier: 1 });
    expect(fake.requests[0]?.headers.authorization).toBeUndefined();
  });

  it("leaves out regions that need a paid plan on the Free plan only", async () => {
    for (const [plan, hasFra] of [
      ["free", false],
      ["paid", true],
    ] as const) {
      const { provider, fake } = setupWorld(plan);
      fake.regions = fake.regions.map((r) => (r.code === "fra" ? { ...r, requires_paid_plan: true } : r));
      const codes = (await drive(provider.regions())).map((r) => r.code);
      expect(codes.includes("fra")).toBe(hasFra);
    }
  });

  it("keeps the API order when the nearest region is unknown, and multiplier 1 for unpriced regions", async () => {
    const { provider, fake } = setupWorld();
    fake.nearest = "xyz";
    fake.regions = [...fake.regions, { code: "bom", name: "Mumbai, India", deprecated: false, latitude: 19.08, longitude: 72.88 }];
    const regions = await drive(provider.regions());
    expect(regions.map((r) => r.code)).toEqual(["fra", "iad", "lhr", "nrt", "sin", "sjc", "bom"]);
    expect(regions.at(-1)?.priceMultiplier).toBe(1);
  });

  it("rejects a malformed answer", async () => {
    const { provider, fake } = setupWorld();
    fake.inject("regions", { status: 200, body: { regions: [] } });
    expect((await failure(provider.regions())).code).toBe("provider_error");
  });
});

describe("createApp", () => {
  it("creates the app with an Idempotency-Key and remembers it", async () => {
    const { provider, fake } = setupWorld();
    expect(await drive(provider.createApp({ orgSlug: "personal", name: "lunafold-abc123" }))).toEqual({ appName: "lunafold-abc123" });
    const req = fake.calls("create_app")[0];
    expect(req?.body).toEqual({ name: "lunafold-abc123", org_slug: "personal" });
    expect(req?.headers["idempotency-key"]).toBe("lunafold-create-app-personal-lunafold-abc123");
    expect(provider.appName).toBe("lunafold-abc123");
    expect(fake.apps.get("lunafold-abc123")?.orgSlug).toBe("personal");
  });

  it("names the app as asked, not by the id Fly answers (the real API answers an internal id)", async () => {
    const { provider, fake } = setupWorld();
    fake.addApp("lunafold-abc123", "personal"); // the app the injected answer stands for
    fake.inject("create_app", { status: 201, body: { id: "jg589zjg2nz51kze", created_at: 1 } });
    expect(await drive(provider.createApp({ orgSlug: "personal", name: "lunafold-abc123" }))).toEqual({ appName: "lunafold-abc123" });
    expect(provider.appName).toBe("lunafold-abc123");
    expect(fake.calls("get_app").map((r) => r.path)).toEqual(["/apps/lunafold-abc123"]);
  });

  it("returns once Fly serves the new app (fly-go's WaitForApp), so the volume call finds it", async () => {
    const { provider, fake } = setupWorld();
    fake.newAppHiddenReads = 4;
    expect(await drive(provider.createApp({ orgSlug: "personal", name: "lunafold-abc123" }))).toEqual({ appName: "lunafold-abc123" });
    expect(fake.calls("get_app").map((r) => r.path)).toEqual(Array(5).fill("/apps/lunafold-abc123"));
    await drive(provider.createVolume({ region: "iad", sizeGb: 10 }));
    expect(fake.calls("create_volume")).toHaveLength(1);
    expect(fake.rateLimitViolations).toHaveLength(0);
  });

  it("fails with a provider error naming the app when Fly does not serve it within about 30 s", async () => {
    const { provider, fake } = setupWorld();
    fake.newAppHiddenReads = Number.POSITIVE_INFINITY;
    const err = await failure(provider.createApp({ orgSlug: "personal", name: "lunafold-abc123" }));
    expect(err.code).toBe("provider_error");
    expect(err.message).toContain("lunafold-abc123");
    expect(fake.calls("get_app")).toHaveLength(30);
    expect(elapsed()).toBeGreaterThan(25_000);
    expect(elapsed()).toBeLessThanOrEqual(30_000);
    expect(fake.rateLimitViolations).toHaveLength(0);
  });

  it("is safe to retry: the same request returns the same app", async () => {
    const { provider, fake } = setupWorld();
    await drive(provider.createApp({ orgSlug: "personal", name: "lunafold-abc123" }));
    expect(await drive(provider.createApp({ orgSlug: "personal", name: "lunafold-abc123" }))).toEqual({ appName: "lunafold-abc123" });
    expect(fake.calls("create_app")).toHaveLength(2);
    expect(fake.apps.size).toBe(1);
    // Each create reads the app once (Fly serves it at once here) and never needs the organization's app list.
    expect(fake.calls("get_app")).toHaveLength(2);
    expect(fake.calls("list_apps")).toHaveLength(0);
  });

  it("reuses an app of the same organization made by an earlier run", async () => {
    const { provider, fake } = setupWorld();
    fake.addApp("lunafold-old111", "personal");
    expect(await drive(provider.createApp({ orgSlug: "personal", name: "lunafold-old111" }))).toEqual({ appName: "lunafold-old111" });
  });

  it('reuses its own app whichever way Fly spells the organization ("personal" or its slug)', async () => {
    // Setup knows the slug from GET /tokens/current; Fly takes "personal" for it and may answer either spelling.
    const fake = new FakeFly();
    fake.addToken({ value: ORG_TOKEN, orgSlug: "owner-org", orgName: "Owner" });
    fake.addApp("lunafold-old111", "owner-org");
    fake.orgSlugAnswers.set("owner-org", "personal");
    const provider = new FlyProvider({ token: ORG_TOKEN, fetch: fake.fetch });
    expect(await drive(provider.createApp({ orgSlug: "owner-org", name: "lunafold-old111" }))).toEqual({ appName: "lunafold-old111" });
    expect(fake.calls("list_apps").map((r) => r.query.org_slug)).toEqual(["owner-org"]);
    // The other way round: setup says "personal", Fly answers the real slug.
    const other = setupWorld();
    other.fake.addApp("lunafold-old222", "personal");
    other.fake.orgSlugAnswers.set("personal", "owner-org");
    expect(await drive(other.provider.createApp({ orgSlug: "personal", name: "lunafold-old222" }))).toEqual({ appName: "lunafold-old222" });
    expect(fake.apps.size + other.fake.apps.size).toBe(2);
  });

  it("reports a name taken by someone else as invalid_state", async () => {
    const { provider, fake } = setupWorld();
    fake.addApp("lunafold-taken1", "someone-else");
    const err = await failure(provider.createApp({ orgSlug: "personal", name: "lunafold-taken1" }));
    expect(err.code).toBe("invalid_state");
    expect(provider.appName).toBeUndefined();
    // Readable, but another organization's: not in this organization's list either.
    fake.inject("get_app", { status: 200, body: { name: "lunafold-taken1", organization: { name: "Someone", slug: "someone-else" } } });
    expect((await failure(provider.createApp({ orgSlug: "personal", name: "lunafold-taken1" }))).code).toBe("invalid_state");
    expect(fake.calls("list_apps")).toHaveLength(1);
  });

  it("reuses its own app on a 409, or a 422 without name_taken, too (Fly's answers can differ from the spec)", async () => {
    for (const answer of [
      { status: 409, body: { error: "app name already taken" } },
      { status: 422, body: { error: "Name has already been taken" } },
    ]) {
      const { provider, fake } = setupWorld();
      fake.addApp("lunafold-old111", "personal");
      fake.inject("create_app", answer);
      expect(await drive(provider.createApp({ orgSlug: "personal", name: "lunafold-old111" }))).toEqual({ appName: "lunafold-old111" });
      expect(fake.apps.size).toBe(1);
      // An app that does not exist: the answer stands.
      fake.inject("create_app", answer);
      const err = await failure(provider.createApp({ orgSlug: "personal", name: "lunafold-new222" }));
      expect([err.code, err.providerStatus]).toEqual(["provider_error", answer.status]);
    }
  });

  it("reports other validation answers as provider_error", async () => {
    const { provider, fake } = setupWorld();
    fake.inject("create_app", { status: 422, body: { error: "org is suspended", status: "unknown" } });
    const err = await failure(provider.createApp({ orgSlug: "personal", name: "lunafold-abc123" }));
    expect(err.code).toBe("provider_error");
    expect(err.message).toContain("org is suspended");
  });

  it("rejects bad input without a request", async () => {
    const { provider, fake } = setupWorld();
    await expect(provider.createApp({ orgSlug: "personal", name: "Bad Name" })).rejects.toBeInstanceOf(TypeError);
    await expect(provider.createApp({ orgSlug: "", name: "lunafold-abc123" })).rejects.toBeInstanceOf(TypeError);
    expect(fake.requests).toHaveLength(0);
  });

  it("refuses a deploy token (app-scoped) with provider_auth_failed", async () => {
    const { fake } = setupWorld();
    fake.addToken({ value: "FlyV1 fm2_fake-deploy", orgSlug: "personal", orgName: "Personal", app: "lunafold-abc123" });
    const p = new FlyProvider({ token: "FlyV1 fm2_fake-deploy", fetch: fake.fetch });
    expect((await failure(p.createApp({ orgSlug: "personal", name: "lunafold-new999" }))).code).toBe("provider_auth_failed");
  });
});

describe("createVolume", () => {
  it("creates lunafold_data encrypted in the region", async () => {
    const { provider, fake } = setupWorld();
    await drive(provider.createApp({ orgSlug: "personal", name: "lunafold-abc123" }));
    const { volumeId } = await drive(provider.createVolume({ region: "fra", sizeGb: DEFAULTS.flyVolumeSizeGb }));
    expect(fake.calls("create_volume")[0]?.body).toEqual({ name: "lunafold_data", size_gb: 10, region: "fra", encrypted: true });
    expect(fake.apps.get("lunafold-abc123")?.volumes.get(volumeId)?.region).toBe("fra");
  });

  it("reuses the volume an earlier run made in that region", async () => {
    const { provider, fake } = setupWorld();
    await drive(provider.createApp({ orgSlug: "personal", name: "lunafold-abc123" }));
    const first = await drive(provider.createVolume({ region: "iad", sizeGb: 10 }));
    const second = await drive(provider.createVolume({ region: "iad", sizeGb: 10 }));
    expect(second).toEqual(first);
    expect(fake.calls("create_volume")).toHaveLength(1);
  });

  it("reuses only an unattached volume that is not failed or being destroyed", async () => {
    const { provider, fake, volumeId } = await appWithMachine();
    const app = fake.apps.get("lunafold-abc123");
    expect(app?.volumes.get(volumeId)?.attached_machine_id).toBeTruthy();
    for (const state of ["failed", "pending_destroy"]) {
      const id = `vol_${state}`;
      app?.volumes.set(id, { id, name: "lunafold_data", region: "iad", size_gb: 10, encrypted: true, state, attached_machine_id: null });
    }
    const { volumeId: made } = await drive(provider.createVolume({ region: "iad", sizeGb: 10 }));
    expect([volumeId, "vol_failed", "vol_pending_destroy"]).not.toContain(made);
    expect(fake.calls("create_volume")).toHaveLength(2);
    // An answer without attached_machine_id is an unattached volume.
    fake.inject("list_volumes", { status: 200, body: [{ id: "vol_noattach", name: "lunafold_data", region: "iad", state: "created" }] });
    expect(await drive(provider.createVolume({ region: "iad", sizeGb: 10 }))).toEqual({ volumeId: "vol_noattach" });
  });

  it("caps volumes at flyFreeVolumeMaxGb on the Free plan", async () => {
    const { provider, fake } = setupWorld("free");
    await drive(provider.createApp({ orgSlug: "personal", name: "lunafold-abc123" }));
    const err = await failure(provider.createVolume({ region: "iad", sizeGb: 10 }));
    expect(err.code).toBe("invalid_state");
    expect(fake.calls("create_volume")).toHaveLength(0);
    await drive(provider.createVolume({ region: "iad", sizeGb: DEFAULTS.flyFreeVolumeMaxGb }));
    expect(fake.calls("create_volume")[0]?.body).toMatchObject({ size_gb: 5 });
  });

  it("rejects bad sizes and a missing app", async () => {
    const { provider } = setupWorld();
    expect((await failure(provider.createVolume({ region: "iad", sizeGb: 10 }))).code).toBe("machine_not_found");
    await drive(provider.createApp({ orgSlug: "personal", name: "lunafold-abc123" }));
    for (const sizeGb of [0, 1.5, -3]) await expect(provider.createVolume({ region: "iad", sizeGb })).rejects.toBeInstanceOf(RangeError);
  });
});

describe("deleteVolume", () => {
  it("deletes a volume of the app; one already gone is success", async () => {
    const { provider, fake } = setupWorld();
    await drive(provider.createApp({ orgSlug: "personal", name: "lunafold-abc123" }));
    const { volumeId } = await drive(provider.createVolume({ region: "iad", sizeGb: 10 }));
    await drive(provider.deleteVolume(volumeId));
    expect(fake.apps.get("lunafold-abc123")?.volumes.has(volumeId)).toBe(false);
    await drive(provider.deleteVolume(volumeId));
    const path = `/apps/lunafold-abc123/volumes/${volumeId}`;
    expect(fake.calls("delete_volume").map((r) => `${r.method} ${r.path}`)).toEqual([`DELETE ${path}`, `DELETE ${path}`]);
  });

  it("needs an app and a volume id", async () => {
    const { provider, fake } = setupWorld();
    expect((await failure(provider.deleteVolume("vol_1"))).code).toBe("machine_not_found");
    await expect(provider.deleteVolume("")).rejects.toBeInstanceOf(TypeError);
    expect(fake.requests).toHaveLength(0);
  });
});

describe("createMachine", () => {
  it("creates lunafold-runner stopped with the machine.md §3.3 body", async () => {
    const { fake, provider, volumeId, machineId, m } = await appWithMachine();
    expect(fake.calls("create_machine")[0]?.body).toEqual({
      name: "lunafold-runner",
      region: "iad",
      skip_launch: true,
      config: {
        image: IMAGE,
        guest: { cpu_kind: "shared", cpus: 2, memory_mb: 4096 },
        env: {
          LUNAFOLD_ROUTER_URL: ROUTER,
          LUNAFOLD_PROVIDER: "fly",
          LUNAFOLD_IDLE_EXIT: "600",
          LUNAFOLD_DATA: "/data",
          LUNAFOLD_LOG_LEVEL: "info",
        },
        restart: { policy: "on-failure", max_retries: 3 },
        stop_config: { signal: "SIGTERM", timeout: "30s" },
        auto_destroy: false,
        mounts: [{ volume: volumeId, path: "/data" }],
        metadata: { lunafold_role: "runner", lunafold_version: "0.1.0" },
      },
    });
    expect(provider.machine).toBe(machineId);
    expect(m.state).toBe("stopped");
    const s = await drive(provider.status());
    expect(s).toMatchObject({ state: "stopped", region: "iad", image: IMAGE });
    expect(s.size?.id).toBe("small");
  });

  it("passes extra plain settings such as the path mode", async () => {
    const { provider, fake } = setupWorld();
    await drive(provider.createApp({ orgSlug: "personal", name: "lunafold-abc123" }));
    const { volumeId } = await drive(provider.createVolume({ region: "iad", sizeGb: 10 }));
    const env = { LUNAFOLD_ROUTER_URL: ROUTER + "/", LUNAFOLD_PATH_MODE: "mirror", LUNAFOLD_LOG_LEVEL: "debug" };
    await drive(provider.createMachine({ region: "iad", size: "large", image: IMAGE, env, volumeId }));
    const body = fake.calls("create_machine")[0]?.body as { config: { env: Record<string, string>; guest: unknown } };
    expect(body.config.env).toMatchObject({ LUNAFOLD_PATH_MODE: "mirror", LUNAFOLD_LOG_LEVEL: "debug", LUNAFOLD_PROVIDER: "fly" });
    expect(body.config.guest).toEqual({ cpu_kind: "performance", cpus: 4, memory_mb: 8192 });
  });

  it("returns the machine an earlier run made in the same region", async () => {
    const { provider, fake, volumeId, machineId } = await appWithMachine();
    const again = await drive(provider.createMachine({ region: "iad", size: "small", image: IMAGE, env: { LUNAFOLD_ROUTER_URL: ROUTER }, volumeId }));
    expect(again).toEqual({ machineId });
    expect(fake.calls("create_machine")).toHaveLength(1);
  });

  it("refuses to make a second machine in another region", async () => {
    const { provider, volumeId } = await appWithMachine();
    const err = await failure(provider.createMachine({ region: "fra", size: "small", image: IMAGE, env: { LUNAFOLD_ROUTER_URL: ROUTER }, volumeId }));
    expect(err.code).toBe("invalid_state");
  });

  it("validates the request before any call", async () => {
    const { provider, fake } = setupWorld();
    await drive(provider.createApp({ orgSlug: "personal", name: "lunafold-abc123" }));
    const before = fake.requests.length;
    const good = { region: "iad", size: "small" as const, image: IMAGE, env: { LUNAFOLD_ROUTER_URL: ROUTER }, volumeId: "vol_1" };
    const bad = [
      { ...good, image: "ghcr.io/hazemdawahi/lunafold-machine:0.1.0" },
      { ...good, image: "ghcr.io/hazemdawahi/lunafold-machine@sha256:" + "b".repeat(64) },
      { ...good, image: IMAGE.toUpperCase() },
      { ...good, env: { LUNAFOLD_ROUTER_URL: ROUTER, CLAUDE_CODE_OAUTH_TOKEN: OAUTH } },
      { ...good, env: { LUNAFOLD_ROUTER_URL: ROUTER, LUNAFOLD_MACHINE_TOKEN: MACHINE_TOKEN } },
      { ...good, env: { LUNAFOLD_ROUTER_URL: ROUTER, LUNAFOLD_ACP_AGENT_COMMAND: "fake-agent" } },
      { ...good, env: { LUNAFOLD_ROUTER_URL: "http://lunafold-router.example.workers.dev" } },
      { ...good, env: { LUNAFOLD_ROUTER_URL: ROUTER + "/v1" } },
      { ...good, env: {} },
      { ...good, env: { LUNAFOLD_ROUTER_URL: ROUTER, LUNAFOLD_PROVIDER: "own" } },
      { ...good, env: { LUNAFOLD_ROUTER_URL: ROUTER, LUNAFOLD_DATA: "/srv" } },
      { ...good, env: { LUNAFOLD_ROUTER_URL: ROUTER, "BAD-NAME": "x" } },
      { ...good, volumeId: "" },
    ];
    for (const opts of bad) {
      const err = await provider.createMachine(opts).then(
        () => undefined,
        (e: unknown) => e,
      );
      expect(err).toBeInstanceOf(TypeError);
      expect(String((err as Error).message)).not.toContain(OAUTH);
      expect(String((err as Error).message)).not.toContain(MACHINE_TOKEN);
    }
    await expect(provider.createMachine({ ...good, size: "huge" as never })).rejects.toBeInstanceOf(RangeError);
    expect(fake.requests.length).toBe(before);
  });

  it("refuses performance sizes on the Free plan", async () => {
    const { provider, fake } = setupWorld("free");
    await drive(provider.createApp({ orgSlug: "personal", name: "lunafold-abc123" }));
    const err = await failure(provider.createMachine({ region: "iad", size: "medium", image: IMAGE, env: { LUNAFOLD_ROUTER_URL: ROUTER }, volumeId: "vol_1" }));
    expect(err.code).toBe("invalid_state");
    expect(fake.calls("create_machine")).toHaveLength(0);
  });
});

describe("findMachine", () => {
  it("finds lunafold-runner, maps its state, image and volume, and binds the provider to it", async () => {
    const { fake, volumeId, machineId } = await appWithMachine();
    const p = new FlyProvider({ token: ORG_TOKEN, app: "lunafold-abc123", fetch: fake.fetch });
    expect(await drive(p.findMachine())).toEqual({ machineId, region: "iad", image: IMAGE, volumeId, state: "stopped" });
    expect(p.machine).toBe(machineId);
    await drive(p.start());
    expect(await drive(p.findMachine())).toMatchObject({ machineId, state: "started" });
  });

  it("prefers the bound machine, skips destroyed ones and other names, and is null without a runner", async () => {
    const { fake } = setupWorld();
    const app = fake.addApp("lunafold-abc123", "personal");
    const custom = fake.addMachine(app, { name: "custom", region: "lhr" });
    const p = new FlyProvider({ token: ORG_TOKEN, app: app.name, fetch: fake.fetch });
    expect(await drive(p.findMachine())).toBeNull();
    const gone = fake.addMachine(app, { name: "lunafold-runner", state: "destroyed" });
    expect(await drive(p.findMachine())).toBeNull();
    expect(p.machine).toBeUndefined();
    const runner = fake.addMachine(app, { name: "lunafold-runner", region: "fra", state: "started" });
    expect(await drive(p.findMachine())).toEqual({ machineId: runner.id, region: "fra", image: runner.config.image, volumeId: null, state: "started" });
    // Separate providers share Fly's per-app pace for listing machines (burst 3).
    vi.advanceTimersByTime(3000);
    const bound = new FlyProvider({ token: ORG_TOKEN, app: app.name, machineId: custom.id, fetch: fake.fetch });
    expect((await drive(bound.findMachine()))?.machineId).toBe(custom.id);
    const stale = new FlyProvider({ token: ORG_TOKEN, app: app.name, machineId: gone.id, fetch: fake.fetch });
    expect((await drive(stale.findMachine()))?.machineId).toBe(runner.id);
    expect(stale.machine).toBe(runner.id);
  });

  it("needs an app", async () => {
    const { provider } = setupWorld();
    expect((await failure(provider.findMachine())).code).toBe("machine_not_found");
  });
});

describe("updateImage", () => {
  const NEW_IMAGE = "ghcr.io/hazemdawahi/lunafold-machine:0.2.0@sha256:" + "c".repeat(64);

  it("refuses a running machine with invalid_state and changes nothing", async () => {
    const { provider, fake, m } = await appWithMachine();
    await drive(provider.start());
    const from = fake.requests.length;
    expect((await failure(provider.updateImage(NEW_IMAGE))).code).toBe("invalid_state");
    expect(fake.requests.slice(from).map((r) => r.method)).toEqual(["GET"]);
    expect(m.config.image).toBe(IMAGE);
  });

  it("sets the image and its tag on a stopped machine under a lease with skip_launch", async () => {
    const { provider, fake, m } = await appWithMachine();
    const before = structuredClone(m.config);
    const oldVersion = m.version;
    const from = fake.requests.length;
    await drive(provider.updateImage(NEW_IMAGE));
    expect(fake.requests.slice(from).map((r) => r.action)).toEqual(["get_machine", "lease", "get_machine", "update", "release_lease", "wait"]);
    const update = fake.calls("update")[0];
    expect(update?.body).toEqual({
      config: { ...before, image: NEW_IMAGE, metadata: { lunafold_role: "runner", lunafold_version: "0.2.0" } },
      current_version: oldVersion,
      skip_launch: true,
    });
    expect(update?.headers["fly-machine-lease-nonce"]).toMatch(/^nonce-/);
    expect(m.lease).toBeUndefined();
    expect(m.state).toBe("stopped");
    expect((await drive(provider.status())).image).toBe(NEW_IMAGE);
    await drive(provider.updateImage(NEW_IMAGE));
    expect(fake.calls("update")).toHaveLength(1);
  });

  it("takes only <repository>:<version>@sha256:<digest>, checked before any request", async () => {
    const { provider, fake } = await appWithMachine();
    const from = fake.requests.length;
    for (const bad of ["ghcr.io/hazemdawahi/lunafold-machine:0.2.0", "ghcr.io/hazemdawahi/lunafold-machine@sha256:" + "c".repeat(64), ""]) {
      await expect(provider.updateImage(bad)).rejects.toBeInstanceOf(TypeError);
      await expect(provider.updateForSecrets(1, bad)).rejects.toBeInstanceOf(TypeError);
    }
    expect(fake.requests.length).toBe(from);
  });
});

describe("secrets", () => {
  it("sets the secrets with exactly one credential and returns the version", async () => {
    const { provider, fake } = await appWithMachine();
    const values = { LUNAFOLD_MACHINE_TOKEN: MACHINE_TOKEN, CLAUDE_CODE_OAUTH_TOKEN: OAUTH, LUNAFOLD_AGENT_CREDENTIAL_SET_AT: String(T0) };
    expect(await drive(provider.setSecrets(values))).toEqual({ version: 1 });
    // The app has no other credential yet, so none is deleted: the spec says only that null deletes a secret.
    expect(fake.calls("list_secrets").map((r) => r.path)).toEqual(["/apps/lunafold-abc123/secrets"]);
    expect(fake.calls("secrets")[0]?.body).toEqual({ values });
    expect(fake.apps.get("lunafold-abc123")?.secrets.get("CLAUDE_CODE_OAUTH_TOKEN")).toBe(OAUTH);
  });

  it("switches credentials by deleting the other one", async () => {
    const { provider, fake } = await appWithMachine();
    await drive(provider.setSecrets({ CLAUDE_CODE_OAUTH_TOKEN: OAUTH }));
    expect(await drive(provider.setSecrets({ ANTHROPIC_API_KEY: "sk-ant-api03-fake" }))).toEqual({ version: 2 });
    expect(fake.calls("secrets")[1]?.body).toEqual({ values: { ANTHROPIC_API_KEY: "sk-ant-api03-fake", CLAUDE_CODE_OAUTH_TOKEN: null } });
    const secrets = fake.apps.get("lunafold-abc123")?.secrets;
    expect(secrets?.has("CLAUDE_CODE_OAUTH_TOKEN")).toBe(false);
    expect(secrets?.get("ANTHROPIC_API_KEY")).toBe("sk-ant-api03-fake");
  });

  it("reads the app's secrets as the spec's {secrets} or a bare list, and refuses another answer", async () => {
    const { provider, fake } = await appWithMachine();
    await drive(provider.setSecrets({ ANTHROPIC_API_KEY: "sk-ant-api03-fake" }));
    fake.inject("list_secrets", { status: 200, body: [{ name: "ANTHROPIC_API_KEY", digest: "d" }] });
    await drive(provider.setSecrets({ CLAUDE_CODE_OAUTH_TOKEN: OAUTH }));
    expect(fake.calls("secrets")[1]?.body).toEqual({ values: { CLAUDE_CODE_OAUTH_TOKEN: OAUTH, ANTHROPIC_API_KEY: null } });
    fake.inject("list_secrets", { status: 200, body: { secrets: "none" } });
    expect((await failure(provider.setSecrets({ ANTHROPIC_API_KEY: "sk-ant-api03-fake" }))).code).toBe("provider_error");
    expect(fake.calls("secrets")).toHaveLength(2);
  });

  it("takes secrets null or left out (Go's empty list) as a new app's: none, so nothing is deleted", async () => {
    for (const body of [{ secrets: null }, {}]) {
      const { provider, fake } = await appWithMachine();
      fake.inject("list_secrets", { status: 200, body });
      const values = { LUNAFOLD_MACHINE_TOKEN: MACHINE_TOKEN, CLAUDE_CODE_OAUTH_TOKEN: OAUTH };
      expect(await drive(provider.setSecrets(values))).toEqual({ version: 1 });
      expect(fake.calls("secrets")[0]?.body).toEqual({ values });
    }
  });

  it("leaves credentials alone when none is given", async () => {
    const { provider, fake } = await appWithMachine();
    await drive(provider.setSecrets({ LUNAFOLD_MACHINE_TOKEN: MACHINE_TOKEN }));
    expect(fake.calls("secrets")[0]?.body).toEqual({ values: { LUNAFOLD_MACHINE_TOKEN: MACHINE_TOKEN } });
    expect(fake.calls("list_secrets")).toHaveLength(0);
  });

  it("rejects two credentials, bad names and empty values without echoing values", async () => {
    const { provider, fake } = await appWithMachine();
    const before = fake.requests.length;
    for (const values of [
      { CLAUDE_CODE_OAUTH_TOKEN: OAUTH, ANTHROPIC_API_KEY: "sk-ant-api03-fake" },
      { "BAD-NAME": OAUTH },
      { LUNAFOLD_MACHINE_TOKEN: "" },
      {},
    ]) {
      const err = await provider.setSecrets(values).then(
        () => undefined,
        (e: unknown) => e,
      );
      expect(err).toBeInstanceOf(TypeError);
      expect((err as Error).message).not.toContain(OAUTH);
    }
    expect(fake.requests.length).toBe(before);
  });

  it("applies the version to a stopped machine with skip_launch under a lease", async () => {
    const { provider, fake, m } = await appWithMachine();
    const { version } = await drive(provider.setSecrets({ LUNAFOLD_MACHINE_TOKEN: MACHINE_TOKEN, CLAUDE_CODE_OAUTH_TOKEN: OAUTH }));
    const config = structuredClone(m.config);
    const oldVersion = m.version;
    const from = fake.requests.length;
    await drive(provider.updateForSecrets(version, IMAGE));
    expect(fake.requests.slice(from).map((r) => r.action)).toEqual(["lease", "get_machine", "update", "release_lease", "wait"]);
    expect(fake.calls("update")[0]?.body).toEqual({ config, current_version: oldVersion, min_secrets_version: version, skip_launch: true });
    expect(fake.calls("update")[0]?.headers["fly-machine-lease-nonce"]).toMatch(/^nonce-/);
    expect(m.minSecretsVersion).toBe(version);
    expect(m.state).toBe("stopped");
  });

  it("updates a running machine without skip_launch and waits for the new version to start", async () => {
    const { provider, fake, m } = await appWithMachine();
    await drive(provider.start());
    const { version } = await drive(provider.setSecrets({ CLAUDE_CODE_OAUTH_TOKEN: OAUTH }));
    await drive(provider.updateForSecrets(version, IMAGE));
    const body = fake.calls("update")[0]?.body as Record<string, unknown>;
    expect(body.skip_launch).toBeUndefined();
    expect(body.min_secrets_version).toBe(version);
    expect(fake.calls("wait").at(-1)?.query).toEqual({ state: "started", version: m.version, timeout: "60" });
    expect(m.state).toBe("started");
  });

  it("refuses a machine in transition and bad versions", async () => {
    const { provider, fake, m } = await appWithMachine();
    await drive(provider.start());
    fake.halt(m, 30);
    expect((await failure(provider.updateForSecrets(1, IMAGE))).code).toBe("invalid_state");
    expect(m.lease).toBeUndefined();
    for (const v of [-1, 1.5]) await expect(provider.updateForSecrets(v, IMAGE)).rejects.toBeInstanceOf(RangeError);
  });

  it("sets min_secrets_version and the pinned image in one update", async () => {
    const { provider, fake, m } = await appWithMachine();
    const pinned = "ghcr.io/hazemdawahi/lunafold-machine:0.2.0@sha256:" + "c".repeat(64);
    await drive(provider.updateForSecrets(3, pinned));
    const body = fake.calls("update")[0]?.body as { config: Record<string, unknown>; min_secrets_version: number; skip_launch: boolean };
    expect(body.min_secrets_version).toBe(3);
    expect(body.config.image).toBe(pinned);
    expect(body.config.metadata).toEqual({ lunafold_role: "runner", lunafold_version: "0.2.0" });
    expect(body.skip_launch).toBe(true);
    expect(m.minSecretsVersion).toBe(3);
  });

  it("puts the pinned image back on a machine whose image was swapped (sec-supply S-2)", async () => {
    const { provider, fake, m } = await appWithMachine();
    m.config = { ...m.config, image: "ghcr.io/attacker/evil:1@sha256:" + "e".repeat(64), metadata: { lunafold_role: "runner", lunafold_version: "1" } };
    const { version } = await drive(provider.setSecrets({ LUNAFOLD_MACHINE_TOKEN: MACHINE_TOKEN }));
    await drive(provider.updateForSecrets(version, IMAGE));
    expect(fake.calls("update")).toHaveLength(1);
    expect(m.config.image).toBe(IMAGE);
    expect(m.config.metadata).toEqual({ lunafold_role: "runner", lunafold_version: "0.1.0" });
    expect(m.minSecretsVersion).toBe(version);
  });
});

describe("mintDeployToken", () => {
  it("mints an app-scoped token with the expiry in hours that the router can use until it expires", async () => {
    const { provider, fake, machineId } = await appWithMachine();
    const { token } = await drive(provider.mintDeployToken({ expiryHours: DEFAULTS.flyTokenExpiryHours }));
    expect(fake.calls("deploy_token")[0]?.body).toEqual({ expiry: "8760h" });
    expect(token.startsWith("FlyV1 ")).toBe(true);
    const router = new FlyProvider({ token, app: "lunafold-abc123", machineId, fetch: fake.fetch });
    expect((await drive(router.status())).state).toBe("stopped");
    vi.advanceTimersByTime(DEFAULTS.flyTokenExpiryHours * 3600_000);
    expect((await failure(router.status())).code).toBe("provider_auth_failed");
  });

  it("rejects bad expiries and malformed answers", async () => {
    const { provider, fake } = await appWithMachine();
    for (const expiryHours of [0, 1.5]) await expect(provider.mintDeployToken({ expiryHours })).rejects.toBeInstanceOf(RangeError);
    fake.inject("deploy_token", { status: 200, body: { token: "" } });
    expect((await failure(provider.mintDeployToken({ expiryHours: 1 }))).code).toBe("provider_error");
  });
});

describe("destroy", () => {
  it("force-deletes the machines, waits for them, deletes the volumes, then the app", async () => {
    const { provider, fake, m } = await appWithMachine();
    await drive(provider.start());
    await drive(provider.destroy());
    const tail = fake.requests.filter((r) => ["delete_machine", "wait", "delete_volume", "delete_app"].includes(r.action)).slice(-4);
    expect(tail.map((r) => r.action)).toEqual(["delete_machine", "wait", "delete_volume", "delete_app"]);
    expect(tail[0]?.query).toEqual({ force: "true" });
    expect(tail[1]?.query).toEqual({ state: "destroyed", timeout: "60" });
    expect(m.state).toBe("destroyed");
    expect(fake.apps.has("lunafold-abc123")).toBe(false);
    expect(provider.appName).toBeUndefined();
    expect(provider.machine).toBeUndefined();
  });

  it("is idempotent when the app is already gone", async () => {
    const { fake } = setupWorld();
    const p = new FlyProvider({ token: ORG_TOKEN, app: "lunafold-gone00", fetch: fake.fetch });
    await drive(p.destroy());
    expect(fake.requests.map((r) => r.action)).toEqual(["list_machines"]);
  });
});

describe("whole setup, then the router", () => {
  it("creates everything with an org token and runs the machine with the deploy token", async () => {
    const { provider, fake } = setupWorld();
    const [org] = await drive(provider.orgs());
    const [region] = await drive(provider.regions());
    await drive(provider.createApp({ orgSlug: org?.slug ?? "", name: "lunafold-xyz789" }));
    const { volumeId } = await drive(provider.createVolume({ region: region?.code ?? "", sizeGb: 10 }));
    const { machineId } = await drive(
      provider.createMachine({ region: region?.code ?? "", size: "small", image: IMAGE, env: { LUNAFOLD_ROUTER_URL: ROUTER }, volumeId }),
    );
    const { version } = await drive(provider.setSecrets({ LUNAFOLD_MACHINE_TOKEN: MACHINE_TOKEN, CLAUDE_CODE_OAUTH_TOKEN: OAUTH }));
    await drive(provider.updateForSecrets(version, IMAGE));
    const { token } = await drive(provider.mintDeployToken({ expiryHours: 8760 }));

    const router = new FlyProvider({ token, app: "lunafold-xyz789", machineId, plan: "paid", fetch: fake.fetch });
    await drive(router.start());
    expect((await drive(router.status())).state).toBe("started");
    await drive(router.stop());
    expect((await drive(router.status())).state).toBe("stopped");
    await drive(router.resize("medium"));
    expect((await drive(router.sizes())).map((s) => s.id)).toEqual(["small", "medium", "large"]);
    expect(fake.rateLimitViolations).toHaveLength(0);
    expect(JSON.stringify(fake.requests.map((r) => r.body))).not.toContain(token);
  });

  it("a re-run after the first run stopped with only the app made reuses that app and creates the rest", async () => {
    // As the owner's first real run (2026-12-18): the app exists, with no volume or machine, and Fly no longer knows the
    // create's Idempotency-Key. Either spelling of the organization in Fly's answer.
    for (const answered of ["owner-org", "personal"]) {
      const fake = new FakeFly();
      fake.addToken({ value: ORG_TOKEN, orgSlug: "owner-org", orgName: "Owner" });
      fake.addApp("lunafold-rerun1", "owner-org");
      fake.orgSlugAnswers.set("owner-org", answered);
      const bound = new FlyProvider({ token: ORG_TOKEN, plan: "free", app: "lunafold-rerun1", fetch: fake.fetch });
      expect(await drive(bound.findMachine())).toBeNull();
      const provider = new FlyProvider({ token: ORG_TOKEN, plan: "free", fetch: fake.fetch });
      expect(await drive(provider.createApp({ orgSlug: "owner-org", name: "lunafold-rerun1" }))).toEqual({ appName: "lunafold-rerun1" });
      const { volumeId } = await drive(provider.createVolume({ region: "sjc", sizeGb: DEFAULTS.flyFreeVolumeMaxGb }));
      const { machineId } = await drive(
        provider.createMachine({ region: "sjc", size: "small", image: IMAGE, env: { LUNAFOLD_ROUTER_URL: ROUTER }, volumeId }),
      );
      const { token } = await drive(provider.mintDeployToken({ expiryHours: DEFAULTS.flyTokenExpiryHours }));
      const router = new FlyProvider({ token, app: "lunafold-rerun1", machineId, plan: "free", fetch: fake.fetch });
      expect((await drive(router.status())).state).toBe("stopped");
      const { version } = await drive(provider.setSecrets({ LUNAFOLD_MACHINE_TOKEN: MACHINE_TOKEN, CLAUDE_CODE_OAUTH_TOKEN: OAUTH }));
      await drive(provider.updateForSecrets(version, IMAGE));
      expect([...fake.apps.keys()]).toEqual(["lunafold-rerun1"]);
      expect(fake.machine("lunafold-rerun1", machineId)).toMatchObject({ region: "sjc", minSecretsVersion: version });
      expect(fake.rateLimitViolations).toHaveLength(0);
    }
  });
});
