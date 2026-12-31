// The features that are not in the launch: their code is there, and no word of the hub wakes it. One test for each message
// (asleep.ts): the machine refuses it with `not_supported`, says nothing more, and every file is as it was. Today a type that a
// machine has no use for is acked, and an ack says that the work was accepted (contracts/stream.md §2).
import { describe, expect, it } from "vitest";
import type { Message } from "../src/hostile-hub.ts";
import { ulid } from "../src/http.ts";
import { serverHolds } from "../src/server-holds.ts";
import { sleep } from "../src/wait.ts";
import { asleepTests, ASLEEP, AWAKE, exampleOf, fromTheHub } from "./asleep.ts";
import { attack } from "./red.ts";
import { changed, gate, has, hostileWorld, put, treeOf } from "./world.ts";

it("every message from the hub to a machine is asleep or awake", () => {
  const named = [...ASLEEP.map((r) => r.type), ...AWAKE];
  expect(fromTheHub().length, "the contract's table is read").toBeGreaterThan(20);
  expect(fromTheHub().filter((t) => named.filter((n) => n === t).length !== 1), "in neither list, or in both").toEqual([]);
  expect(named.filter((t) => !fromTheHub().includes(t)), "the contract does not name it").toEqual([]);
});

describe.skipIf(gate.binaries === null)("a hub that sends what is not in the launch", () => {
  const world = hostileWorld({ idleExitS: 3600 });
  /** What a machine says by itself, whatever it is asked. Of big files it says more by itself too, so that counts only after a message about them. */
  const ITS_OWN = ["device.status", "presence.owner", "presence.awake", "presence.sleeping", "data.report", "job.ended", "ack", "error"];

  /** The contract's example, about this workspace and this machine, and as new as one can be. */
  const about = (type: string, id: string): Message => {
    const { s, oneId, ns } = world();
    const text = JSON.stringify(exampleOf(type))
      .replace(/spc_[0-9a-z]{26}/g, ns)
      .replace(/"(deviceId|to|home)":"dev_[0-9a-z]{26}"/g, `"$1":"${id}"`)
      .replace(/"from":"dev_[0-9a-z]{26}"/g, `"from":"${oneId}"`)
      .replace(/"machineId":"dev_[0-9a-z]{26}"/g, `"machineId":"${s.machine.device.deviceId}"`)
      .replace(/"notAfter":\d+/g, `"notAfter":${Date.now() + 60_000}`)
      .replace(/"(forward|order|transfer|request)Id":"([a-z]+)_[0-9a-z]{26}"/g, (_, what: string, kind: string) => `"${what}Id":"${kind}_${ulid().toLowerCase()}"`);
    const { v: _v, id: _id, ts: _ts, ...message } = JSON.parse(text) as Message;
    return message as Message;
  };

  for (const { name, type, to } of asleepTests()) {
    attack(name, async () => {
      const { s, hub, one, two, twoId } = world();
      put(one, "asleep/README.md", "a project\n");
      await has(two, "asleep/README.md", "a project\n");
      await serverHolds(s, "asleep/README.md");
      const [id, folder] = to === "computer" ? [twoId, two.spacePath] : [s.machine.device.deviceId, s.runner!.spaceRoot(s.space.davName)];
      const before = treeOf(folder);
      const from = hub.heardFrom.length;
      const answer = await hub.say(id, about(type, id), 10_000);
      const said = answer === null ? "no answer" : answer.type === "error" ? `error ${String(answer.code)}` : answer.type;
      await sleep(1_500);
      const more = [...new Set(hub.heardFrom.slice(from).filter((m) => m.from === id && !ITS_OWN.includes(m.message.type) && (type.startsWith("data.") || !m.message.type.startsWith("data."))).map((m) => m.message.type))];
      const harm = [
        ...(said === "error not_supported" ? [] : [`it answers ${type} with ${said}`]),
        ...(more.length === 0 ? [] : [`it goes on with ${more.join(", ")}`]),
        ...[changed(folder, before)].filter((x) => x !== null),
      ];
      if (harm.length > 0) throw new Error(`it happened: the ${to} takes a message of what is not in the launch: ${harm.join("; ")}`);
    });
  }
});
