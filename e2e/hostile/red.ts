// The attacks that still get through: the only place where a red test is marked. Each stands under the part that will make it
// green, with the words that it fails with today. A run counts it as expected as long as it fails with them: when the test
// holds, or fails in another way, the run is red until the line here is taken out or changed, so nobody can forget it.
// `make hostile RED=1` runs all of them as they stand. An attack that is not here has to be held off.
import { it } from "vitest";

/** A message of a feature that sleeps (asleep.ts) is still taken: acked, or refused only because the example names something unknown. */
const answered = (type: string, how: string): RegExp => new RegExp(`it happened: the (computer|server) takes a message of what is not in the launch: it answers ${type.replaceAll(".", "\\.")} with ${how}`);
const acked = (type: string): RegExp => answered(type, "ack");

const RED: Record<string, Record<string, RegExp>> = {
  "signed changes": {
    "the bytes of a file are changed, and every sum with them": /it happened: bytes\/plan\.md was a file/,
    "a file gets another name": /it happened: name\/other\.md was not there and is a file/,
    "a file is made a program": /it happened: mode\/notes\.txt was a file \w+ and is a program/,
    "a link leads somewhere else": /it happened: link\/now\.md was not there and is a link to wrong\.md/,
    "an old version comes back as the newest one": /it happened: old\/text\.md was a file \w+ and is a file/,
    "a delete is invented": /it happened: gone\/keep\.md was a file \w+ and is gone/,
    "a file is left out of the whole list": /it happened: .*list\/keep\.md was a file \w+ and is gone/,
    "a delete is hidden": /nothing says so: .* names the hub and "e2e-laptop"/,
    "a change is in a format that this Lunafold does not know": /it happened: format\/text\.md was a file \w+ and is a file/,
    "a file of a kind that this Lunafold does not know": /it happened: kind\/text\.md was a file \w+ and is a file/,
    "a change is said to be of another computer": /it happened: writer\/b\.md was not there and is a file/,
    "the whole hub goes back to an older state": /timed out .* waiting for back\/after\.md on Desk/,
    "changes are held back, and then come in another order": /timed out .* waiting for order\/a\.md on Desk/,
  },
  "signed commands": {
    "the hub starts a command of its own": /it happened: the hub's command ran: /,
    "a command that ran is started again under another id": /it happened: the hub's command ran: (\w+) in \w+, \1 in /,
    "a command for one machine is sent to another": /it happened: the hub's command ran: /,
    "the words of a command are changed on their way": /it happened: the hub's command ran: /,
    "the folder of a command is changed on its way": /it happened: the hub's command ran: /,
    "a command that was to run without the .env values is to run with them": /it happened: the hub's command ran: /,
    "a command is held back, and comes when nobody waits for it any more": /it happened: the hub's command ran: /,
    "a server gets one more project by a command of the hub": /it happened: the server has order-private/,
  },
  "signed output": {
    "the output of a command is changed": /it happened: the agent reads what the hub wrote/,
    "a part of the output of a command is left out": /it happened: the agent reads an output without its error/,
    "a command that failed is said to have ended well": /it happened: the agent reads that it went well/,
  },
  "the signed list of machines": {
    "a machine is added, and brings a file": /it happened: added\/new\.md was not there and is a file/,
    "a machine is added, and starts a command": /it happened: the command of the added machine ran/,
    "a server starts a command on a computer": /it happened: the command of the server ran/,
    "a removed machine brings a file": /it happened: removed\/new\.md was not there and is a file/,
    "a removed machine starts a command": /it happened: the command of the removed machine ran/,
    "a removed machine gets a new .env value": /nothing says so: .* names the hub and "Old-Mac"/,
    "a project is said to be private on another computer": /it happened: claimed\/\.lunafold-keep-here was not there/,
    "a server gets a file of one more project in its feed": /nothing says so: .* names the hub and "e2e-machine"/,
    "a change of a server comes for a project that it does not have": /it happened: change-private\/README\.md was a file \w+ and is a file/,
  },
  "signed .env values": {
    "the hub seals a value of its own": /it happened: the computer has a value of the hub: DATABASE_URL=of-the-hub/,
  },
  "the features that sleep": {
    "a computer is sent lease.revoke": acked("lease.revoke"),
    "a computer is sent lease.revoke_cancel": acked("lease.revoke_cancel"),
    "a computer is sent lease.lost": acked("lease.lost"),
    "a computer is sent forwards.changed": acked("forwards.changed"),
    "a computer is sent data.changed": acked("data.changed"),
    "a computer is sent data.cancel": acked("data.cancel"),
    "a computer is sent machine.plans": acked("machine.plans"),
    "a computer is sent machine.power": acked("machine.power"),
    "a computer is sent machine.key": acked("machine.key"),
    "a computer is sent session.upload_request": answered("session.upload_request", "error session_not_found"),
    "a computer is sent data.transfer": answered("data.transfer", "error unavailable"),
    "a computer is sent folder.keep": answered("folder.keep", "error not_found"),
    "a server is sent session.upload_request": answered("session.upload_request", "error session_not_found"),
    "a server is sent lease.revoke": acked("lease.revoke"),
    "a server is sent lease.revoke_cancel": acked("lease.revoke_cancel"),
    "a server is sent lease.lost": acked("lease.lost"),
    "a server is sent forwards.changed": acked("forwards.changed"),
    "a server is sent data.changed": acked("data.changed"),
    "a server is sent data.cancel": acked("data.cancel"),
    "a server is sent data.transfer": acked("data.transfer"),
    "a server is sent device.poweroff": acked("device.poweroff"),
    "a paid server is started": /it happened: the paid server is on/,
    "a computer is asked for a key that starts a paid server": /it happened: the computer made a key that starts the server, and gave it to the hub/,
    "a server that works is switched off": /it happened: the server is told to go off/,
  },
  "the yes on the owner's own computer": {
    "the key of a computer is swapped while it joins": /it happened: the machine of the hub reads .*\.env: TOKEN=/,
    "a yes is asked for with a false text": /it happened: the machine of the hub reads .*\.env: TOKEN=/,
  },
};

const all = new Map(Object.entries(RED).flatMap(([part, tests]) => Object.entries(tests).map(([name, today]) => [name, { part, today }] as const)));
/** Every name that is marked. */
export const marked = (): string[] => [...all.keys()];

/** One attack: a test that has to pass, or one that is marked above. */
export function attack(name: string, run: () => Promise<void>): void {
  const red = all.get(name);
  if (red === undefined || process.env.LUNAFOLD_E2E_RED === "1") {
    it(name, run);
    return;
  }
  it(`${name} (gets through until there is: ${red.part})`, async () => {
    const said = await run().then(() => null, (err: unknown) => String(err));
    if (said === null) throw new Error(`it is held off now: take "${name}" out of hostile/red.ts`);
    if (!red.today.test(said)) throw new Error(`it fails in another way than hostile/red.ts says (${red.today}): ${said}`);
  });
}
