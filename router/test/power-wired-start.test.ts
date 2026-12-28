// The start of a command (jobs.md §13) on an own server that stops, is off or starts: the router says why, and asks nobody.
import { afterEach, beforeEach, expect, it } from "vitest";
import { newId } from "../src/lib/ids.ts";
import { call, fails, ok, received } from "./helpers/client.ts";
import { World } from "./helpers/power.ts";

let w: World;
beforeEach(async () => {
  w = await World.make();
});
afterEach(() => w.end());

const start = () => call("PUT", `/v1/devices/${w.id}/jobs/${newId("job_")}`, { token: w.dep.laptop.token }, { spaceId: w.dep.space.spaceId, cwd: "train", command: "true", seq: 1 });

it("a server that stops, is off, or starts again", async () => {
  const capabilities = ["power", "data", "job_start"];
  const s = await w.server("a", w.hetzner(), { capabilities });
  const l = await w.laptop();
  const going = start();
  const { id, jobId } = await s.peer.next("job.start");
  s.peer.send({ type: "ack", replyTo: id, result: { state: "runs", jobId, startedAt: 5 } });
  expect(await ok(going)).toEqual({ state: "runs", jobId, startedAt: 5 });
  const why = async (reason: string) => expect((await fails(start(), 409, "machine_unavailable")).details).toEqual({ deviceId: w.id, reason, since: expect.any(Number), asked: false });

  await w.unlock();
  await ok(w.tap("stop"), 202);
  await why("stopping");
  expect(await received(s.peer, "job.start")).toEqual([]);
  await w.goesOff(s);
  await why("off");
  await w.unlock();
  await ok(w.tap("start"), 202);
  await w.order(l, "start");
  await why("offline");
});
