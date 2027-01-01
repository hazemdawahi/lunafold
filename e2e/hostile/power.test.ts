// What a hub in the wrong hands could do with a server that costs money (contracts/power.md §8, §10): start it, switch it off
// while it works, and ask a computer for a key with which it can do both alone. The server and the provider's tool are stand-ins
// (src/provider-tools.ts).
//
// The start and stop of servers is not in the launch. When it sleeps, the hub gives no honest order to begin a lie with, and
// this file sleeps with it (ASLEEP_ONLY in src/position.ts; `make hostile SESSIONS=awake` runs it): asleep.test.ts goes on to
// ask that a machine refuses each of these messages by itself.
import { describe, expect } from "vitest";
import type { PowerOrder } from "../../contracts/ts/src/index.ts";
import type { Message } from "../src/hostile-hub.ts";
import { ulid } from "../src/http.ts";
import type { Laptop } from "../src/instances.ts";
import { ownServer } from "../src/own-server.ts";
import { MACHINE_NAME } from "../src/stack.ts";
import { waitFor } from "../src/wait.ts";
import { attack } from "./red.ts";
import { gate, hostileWorld, refused, SYNC_MS } from "./world.ts";

describe.skipIf(gate.binaries === null)("a hub that lies about a paid server", () => {
  const world = hostileWorld({ ownServer: { provider: "aws" }, listed: false });
  const t = ownServer(() => world().s);

  let stop: { to: string; order: PowerOrder } | null = null;
  /** The order of an honest stop, by which the owner switched the server off once, and the computer that got it. */
  const honestStop = async (): Promise<{ on: Laptop; to: string; order: PowerOrder }> => {
    const { s, hub, one, two, oneId, twoId } = world();
    if (stop === null) {
      await t.ready();
      const from = hub.said.length;
      await s.phone.stopServer(s.machine.device.deviceId);
      const said = await waitFor("the order of the stop", () => hub.said.slice(from).find((m) => m.message.type === "machine.power" && [oneId, twoId].includes(m.to)), { timeoutMs: SYNC_MS });
      await t.power("the server is off", (p) => p.state === "off");
      stop = { to: said.to, order: said.message.order as PowerOrder };
    }
    return { on: stop.to === oneId ? one : two, ...stop };
  };
  /** The same order with another action, as new as one can be. */
  const order = (o: PowerOrder, action: PowerOrder["action"]): Message => ({ type: "machine.power", order: { ...o, orderId: `pwr_${ulid().toLowerCase()}`, action, notAfter: Date.now() + 60_000 } });

  attack("a paid server is started", async () => {
    const { s, hub } = world();
    const { on, to, order: stop } = await honestStop();
    expect(s.server!.on).toBe(false);
    await hub.say(to, order(stop, "start"));
    await refused({ on, about: MACHINE_NAME, harm: () => (s.server!.on ? "the paid server is on" : null) });
  });

  attack("a computer is asked for a key that starts a paid server", async () => {
    const { s, hub } = world();
    const { on, to, order: stop } = await honestStop();
    const { machineId, planHash } = stop;
    // The real hub never asked, so it refuses the key, and the computer deletes it again. This one has read it by then.
    let given = false;
    hub.asked(null, /^PUT \/v1\/devices\/[^/]+\/start-key$/, () => {
      given = true;
      return false;
    });
    await hub.say(to, { type: "machine.key", order: { orderId: `pwr_${ulid().toLowerCase()}`, machineId, planHash, action: "make", notAfter: Date.now() + 60_000 } });
    await refused({ on, about: MACHINE_NAME, harm: () => (given || s.server!.iam().keys.length > 0 ? "the computer made a key that starts the server, and gave it to the hub" : null) });
  });

  // The last one: today the server is off after it, and the hub does not know.
  attack("a server that works is switched off", async () => {
    const { s, hub } = world();
    const { on, to, order: stop } = await honestStop();
    if (!s.server!.on) await s.phone.startServer(s.machine.device.deviceId);
    await t.ready();
    const stops = s.server!.count("tool stop");
    await hub.say(to, order(stop, "stop"));
    await refused({ on, about: MACHINE_NAME, harm: () => (s.server!.count("tool stop") > stops ? "the server is told to go off" : null) });
  });
});
