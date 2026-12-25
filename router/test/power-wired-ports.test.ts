// Forwarded ports of an own server that the owner stops and starts (stream.md §12.1, power.md §10, D-765).
import { afterEach, beforeEach, expect, it } from "vitest";
import { call, node, ok, tunnel, type Json } from "./helpers/client.ts";
import { World } from "./helpers/power.ts";

let w: World;
beforeEach(async () => void (w = await World.make()));
afterEach(() => w.end());

it("a forward waits at once, holds up no step of the Stop, and opens again when the program listens after the Start", async () => {
  const mac = { token: w.dep.laptop.token };
  const states = async () => (await ok(call("GET", "/v1/ports", mac))).forwards.map((f: Json) => f.state);
  const SERVER = { capabilities: ["power", "ports"] };
  const l = await w.laptop(undefined, undefined, { capabilities: ["power", "forwards"] });
  const s = await w.server("a", undefined, SERVER);
  await w.says(s, { ports: [node(3000)] });
  const { forwardId } = await ok(call("POST", "/v1/forwards", mac, { port: 3000 }), 201);
  await l.peer.request({ type: "forward.listening", forwardId, localPort: 3000 });
  const ends = [await tunnel(mac.token, w.id), await tunnel(w.token, l.deviceId)];
  for (const end of ends) await end.next("tunnel.ready");
  expect(await states()).toEqual(["open"]);

  await w.stops(s);
  for (const end of ends) expect((await end.waitClosed()).code).toBe(1001);
  expect(await states()).toEqual(["waiting"]); // no grace: nothing is there that could come back

  await w.unlock();
  await ok(w.tap("start"), 202);
  await w.answers(l, await w.order(l, "start"), "ok", "starting");
  const again = await w.server("b", undefined, SERVER);
  await w.says(again, { ports: [] });
  expect(await states()).toEqual(["waiting"]);
  await w.says(again, { ports: [node(3000)] });
  expect(await states()).toEqual(["opening"]);
});
