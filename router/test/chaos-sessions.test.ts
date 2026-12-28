// Chaos sessions (docs/chaos/chaos-sessions.md): router behaviour the session scenarios found wrong.
// FakeMachineProvider under a fake clock; one deployment for the file.
import { runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { setClock } from "../src/lib/clock.ts";
import { bootstrap, call, device, ok, type Deployment, type Peer } from "./helpers/client.ts";

const clock = { t: Date.now() + 3_600_000 };
const fake = new FakeMachineProvider("fly", "paid");
let dep: Deployment;
const peers: Peer[] = [];
const stub = () => env.CONTROL.getByName("control");

/** Runs the machine part of the DO alarm now and returns machine.state. */
const tickedState = () =>
  runInDurableObject(stub(), async (instance: Control) => {
    const app = (instance as unknown as { app: App }).app;
    app.machine.tick(clock.t);
    return app.machine.state(clock.t);
  });

/** When the machine part wants the next DO alarm. */
const deadline = () => runInDurableObject(stub(), (instance: Control) => (instance as unknown as { app: App }).app.machine.nextDeadline(clock.t));

beforeAll(async () => {
  setClock(() => clock.t);
  fake.now = () => clock.t;
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
});

afterAll(() => {
  for (const p of peers) p.close();
  setClock(null);
  setProviderFactory(null);
});

describe("a runner silent past offlineAfterMs, then seen again on the same socket (modes.md §8, CR-22)", () => {
  it("is ready again without a new hello, so sessions that want the machine are granted to it", async () => {
    const { peer } = await device(dep.machine.token, "machine");
    peers.push(peer);
    expect(await tickedState()).toBe("ready");
    // The runner process is stopped (SIGSTOP, a paused VM): no frame for longer than offlineAfterMs.
    clock.t += DEFAULTS.offlineAfterMs + 1_000;
    expect(await tickedState()).toBe("stopped");
    // It continues: its next frame arrives on the welcomed socket it never lost, and it sends no new hello. Nothing else
    // wakes a quiet hub, so that frame has to set the alarm that finds it.
    expect((await peer.request({ type: "lease.renew", leases: [] })).type).toBe("ack");
    expect(await deadline()).toBeLessThanOrEqual(clock.t + DEFAULTS.presenceCheckIntervalMs);
    expect(await tickedState()).toBe("ready");
  });

  it("is ready again also after every start that the owner asked for meanwhile has failed", async () => {
    const { peer } = await device(dep.machine.token, "machine");
    peers.push(peer);
    clock.t += DEFAULTS.offlineAfterMs + 1_000;
    await ok(call("POST", "/v1/machine/start", { token: dep.admin.token }), 202);
    while ((await tickedState()) === "starting") clock.t += DEFAULTS.machineStartTimeoutMs;
    expect(await tickedState()).toBe("failed");
    expect(await deadline(), "nobody is there, so nobody looks").toBeNull();
    expect((await peer.request({ type: "lease.renew", leases: [] })).type).toBe("ack");
    expect(await deadline()).toBeLessThanOrEqual(clock.t + DEFAULTS.presenceCheckIntervalMs);
    expect(await tickedState()).toBe("ready");
  });
});
