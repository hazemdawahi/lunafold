// Integration phase 2 (docs/integration/router.md): the providers/ factory registered at module load and the provider
// configuration (R10, machine worklist 1), the SEC-12 image check by digest (machine worklist 2) and the router version
// without a build-time define (R9).
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { FakeMachineProvider, type CreateProvider, type ProviderConfig } from "../../contracts/ts/src/machine-provider.ts";
import { createProvider } from "../../providers/src/index.ts";
import { ROUTER_VERSION } from "../src/control/app.ts";
import { providerFor, setProviderFactory } from "../src/control/provider.ts";
import type { Env } from "../src/env.ts";
import { bootstrap, call, device, ok, sleep, webLogin, type Deployment, type Json, type Web } from "./helpers/client.ts";

const base = env as Env;
const withVars = (vars: Partial<Env>): Env => ({ ...base, FLY_APP_NAME: undefined, FLY_MACHINE_ID: undefined, FLY_PLAN: undefined, LOCAL_PROVIDER_URL: undefined, ...vars });

describe("provider factory (R10, machine.md §2, config.md §4)", () => {
  // Runs first, before any test replaces the factory: the module registered providers/ createProvider on load.
  it("uses providers/ createProvider without any test setup", () => {
    const own = providerFor(withVars({ LUNAFOLD_MACHINE_PROVIDER: "own" }));
    expect(own).not.toBeNull();
    expect(own!.kind).toBe("own");
    const local = providerFor(withVars({ LUNAFOLD_MACHINE_PROVIDER: "local", LOCAL_PROVIDER_URL: "http://127.0.0.1:18400" }));
    expect(local!.kind).toBe("local");
    const fly = providerFor(withVars({ LUNAFOLD_MACHINE_PROVIDER: "fly", FLY_APP_NAME: "lunafold-test", FLY_MACHINE_ID: "machine-1" }));
    expect(fly!.kind).toBe("fly");
  });

  it("answers null for kind none and for a configuration the factory refuses (local without a URL)", () => {
    expect(providerFor(withVars({ LUNAFOLD_MACHINE_PROVIDER: "none" }))).toBeNull();
    expect(providerFor(withVars({ LUNAFOLD_MACHINE_PROVIDER: "local" }))).toBeNull();
  });

  it("passes LOCAL_PROVIDER_URL and the Fly vars, and builds a new provider when one of them changes", () => {
    const seen: ProviderConfig[] = [];
    const spy: CreateProvider = (config) => {
      seen.push(config);
      return createProvider(config);
    };
    setProviderFactory(spy);
    try {
      const a = providerFor(withVars({ LUNAFOLD_MACHINE_PROVIDER: "local", LOCAL_PROVIDER_URL: "http://127.0.0.1:8790" }));
      expect(seen).toEqual([{ kind: "local", localProviderUrl: "http://127.0.0.1:8790" }]);
      expect(providerFor(withVars({ LUNAFOLD_MACHINE_PROVIDER: "local", LOCAL_PROVIDER_URL: "http://127.0.0.1:8790" }))).toBe(a);
      expect(providerFor(withVars({ LUNAFOLD_MACHINE_PROVIDER: "local", LOCAL_PROVIDER_URL: "http://127.0.0.1:8791" }))).not.toBe(a);

      const flyVars = { LUNAFOLD_MACHINE_PROVIDER: "fly" as const, FLY_API_TOKEN: "fake-fly-token", FLY_APP_NAME: "lunafold-x", FLY_MACHINE_ID: "m1" };
      const paid = providerFor(withVars({ ...flyVars, FLY_PLAN: "paid" }));
      expect(seen.at(-1)).toEqual({ kind: "fly", flyApiToken: "fake-fly-token", flyApp: "lunafold-x", flyMachineId: "m1", flyPlan: "paid" });
      const free = providerFor(withVars({ ...flyVars, FLY_PLAN: "free" }));
      expect(free).not.toBe(paid);
      expect(seen.at(-1)!.flyPlan).toBe("free");
    } finally {
      setProviderFactory(null);
    }
  });
});

describe("with a deployment: version (R9) and the image check by digest (machine worklist 2, SEC-12)", () => {
  const fake = new FakeMachineProvider("fly", "paid");
  const expected = env.LUNAFOLD_MACHINE_IMAGE!;
  const digest = expected.slice(expected.indexOf("@"));
  let dep: Deployment;
  let web: Web;

  const imageWarning = async () =>
    ((await ok(call("GET", "/v1/status", { cookie: web.cookie }))).warnings as Json[]).find((w) => w.code === "security_event" && w.details?.event === "machine_image_mismatch");

  /** A runner hello makes the router read ProviderStatus (and its image) once. */
  async function helloWith(image: string | null): Promise<void> {
    fake.image = image;
    const before = fake.calls.filter((c) => c === "status").length;
    const { peer } = await device(dep.machine.token, "machine");
    for (let i = 0; i < 200 && fake.calls.filter((c) => c === "status").length === before; i++) await sleep(5);
    // The status result is applied after the provider call resolves.
    for (let i = 0; i < 20; i++) await sleep(5);
    peer.close();
  }

  beforeAll(async () => {
    setProviderFactory(() => fake);
    dep = await bootstrap("fly");
    web = await webLogin(dep.admin.token);
  });

  afterAll(() => setProviderFactory(null));

  it("reports version 0.0.0-dev without the release define, in /v1/health and the deployment status", async () => {
    expect(ROUTER_VERSION).toBe("0.0.0-dev");
    const health = await ok(call("GET", "/v1/health", { token: dep.laptop.token }));
    expect(health.version).toBe("0.0.0-dev");
    const status = await ok(call("GET", "/v1/status", { token: dep.laptop.token }));
    expect(status.routerVersion).toBe("0.0.0-dev");
  });

  it("accepts the same digest under another registry spelling, and a provider that reports no image", async () => {
    expect(expected).toMatch(/@sha256:[0-9a-f]{64}$/);
    await helloWith(`registry-1.docker.io/hazemdawahi/lunafold-machine:0.0.0-test${digest}`);
    expect((await ok(call("GET", "/v1/machine", { cookie: web.cookie }))).image).toBe(`registry-1.docker.io/hazemdawahi/lunafold-machine:0.0.0-test${digest}`);
    expect(await imageWarning()).toBeUndefined();
    await helloWith(null);
    expect(await imageWarning()).toBeUndefined();
  });

  it("raises machine_image_mismatch for another digest", async () => {
    const other = `ghcr.io/hazemdawahi/lunafold-machine:0.0.0-test@sha256:${"cd".repeat(32)}`;
    await helloWith(other);
    const w = await imageWarning();
    expect(w?.details).toEqual({ event: "machine_image_mismatch", expected, actual: other });
  });
});
