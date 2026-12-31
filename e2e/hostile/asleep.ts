// Which messages of the hub (contracts/stream.md §5, direction R→D) belong to a feature that is not in the launch. A machine
// refuses each of them by itself, whatever the hub says: that the hub does not send it protects nobody from a hub in the wrong
// hands. Every other message is in AWAKE. asleep.test.ts holds both lists against the contract, so a new message has to be in
// one of them.
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import type { Message } from "../src/hostile-hub.ts";
import { REPO_ROOT } from "../src/paths.ts";

export type Kind = "computer" | "server";
interface Row {
  type: string;
  /** What sleeps. */
  of: string;
  /** Without it: both kinds. */
  to?: Kind;
}

const sleeps = (of: string, types: string[], to?: Kind): Row[] => types.map((type) => ({ type, of, ...(to !== undefined && { to }) }));

export const ASLEEP: Row[] = [
  ...sleeps("sessions of our own", [
    "session.create", "session.prompt", "session.cancel", "session.set_mode", "session.permission_response", "session.elicitation_response",
    "session.upload_request", "lease.granted", "lease.revoke", "lease.revoke_cancel", "lease.lost", "agent.sign_in", "agent.sign_in_cancel",
  ]),
  ...sleeps("the start and stop of servers", ["machine.plans", "machine.power", "machine.key"], "computer"),
  ...sleeps("the ports of a server", ["forwards.changed"]),
  ...sleeps("the separate way of big files", ["data.changed", "data.transfer", "data.cancel"]),
  ...sleeps("the page changes something", ["folder.keep"], "computer"),
  // The last one: a server that takes it goes down.
  ...sleeps("the start and stop of servers", ["device.poweroff"], "server"),
];

/** What the launch needs, or what brings about nothing but a wait. */
export const AWAKE = [
  "welcome", "device.copied", "settings.changed", "sync.head", "guard.resolved", "lock.changed", "values.changed", "folder.kept",
  "job.start", "job.read", "job.stop", "state.compare", "device.drain",
];

/** Every message from the hub to a device that stream.md §5 names. */
export function fromTheHub(): string[] {
  const rows = readFileSync(join(REPO_ROOT, "contracts", "stream.md"), "utf8").matchAll(/^\| (`[^|]+`) \| R→D \|/gm);
  return [...rows].flatMap((m) => [...m[1]!.matchAll(/`([a-z._]+)`/g)].map((t) => t[1]!));
}

/** The contract's own example of a message. */
export function exampleOf(type: string): Message {
  const dir = join(REPO_ROOT, "contracts", "examples", "stream");
  for (const f of readdirSync(dir).sort()) {
    const it = JSON.parse(readFileSync(join(dir, f), "utf8")) as Message;
    if (it.type === type) return it;
  }
  throw new Error(`contracts/examples/stream has no ${type}`);
}

/** Each message with each kind of machine that could get it: the name of its test. */
export const asleepTests = (): { name: string; type: string; of: string; to: Kind }[] =>
  ASLEEP.flatMap((r) => (r.to === undefined ? (["computer", "server"] as const) : [r.to]).map((to) => ({ name: `a ${to} is sent ${r.type}`, type: r.type, of: r.of, to })));
