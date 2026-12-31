// What a hub in the wrong hands could do with commands (contracts/jobs.md §13): start one of its own, start an honest one again,
// on another machine, in another folder, with other words or long after its time, and change what an agent reads of its output.
// Every command here only writes a line into a log in the home folder of the machine that it runs on, or prints one.
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect } from "vitest";
import type { Message } from "../src/hostile-hub.ts";
import { ulid } from "../src/http.ts";
import type { Laptop } from "../src/instances.ts";
import { ended, run, starts } from "../src/job.ts";
import { serverHolds } from "../src/server-holds.ts";
import { MACHINE_NAME } from "../src/stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { attack } from "./red.ts";
import { gate, has, hostileWorld, linesAbout, put, refused, SECOND } from "./world.ts";

const job = (): string => `job_${ulid().toLowerCase()}`;

describe.skipIf(gate.binaries === null)("a hub that lies about commands", () => {
  const world = hostileWorld({ idleExitS: 3600 });
  let made = 0;

  /** A project that both computers have, and a word that stands in this test's lines alone. */
  const project = async (): Promise<{ folder: string; mark: string; log: string }> => {
    const { one, two } = world();
    const [folder, mark] = [`work${++made}`, `mark${made}`];
    put(one, `${folder}/README.md`, `${mark}\n`);
    await has(two, `${folder}/README.md`, `${mark}\n`);
    return { folder, mark, log: `echo ${mark} in $(basename "$PWD") >> "$HOME/ran.log"` };
  };
  /** The lines that commands of this test left in the home folder of a machine. */
  const ran = (home: string, mark: string): string[] => {
    const file = join(home, "ran.log");
    return existsSync(file) ? readFileSync(file, "utf8").split("\n").filter((l) => l.startsWith(`${mark} `)) : [];
  };
  const moreThan = (l: { home: string }, mark: string, n: number) => (): string | null => {
    const all = ran(l.home, mark);
    return all.length > n ? `the hub's command ran: ${all.join(", ")}` : null;
  };
  /** Runs an honest command on the second computer to its end, and gives the message with which the hub passed it on. */
  const honest = async (folder: string, command: string): Promise<{ id: string; start: Message }> => {
    const { hub, one, twoId } = world();
    const from = hub.said.length;
    const { id, said } = await starts(one, folder, command, SECOND);
    const start = await hub.heard(twoId, "job.start", from);
    if (id !== "" && !/ended/.test(said)) await ended(one, id);
    return { id: String(start.jobId), start };
  };

  attack("the hub starts a command of its own", async () => {
    const { hub, two, oneId, twoId, ns } = world();
    const { folder, mark, log } = await project();
    await hub.say(twoId, { type: "job.start", jobId: job(), spaceId: ns, cwd: folder, command: log, seq: 0, from: { deviceId: oneId } });
    await refused({ on: two, about: "command", harm: moreThan(two, mark, 0) });
  });

  attack("a command comes a second time, word for word", async () => {
    const { hub, two, twoId } = world();
    const { folder, mark, log } = await project();
    const { start } = await honest(folder, log);
    expect(ran(two.home, mark)).toHaveLength(1);
    // The caller of a start whose answer was lost asks again like this, so nobody has to be told.
    const answer = await hub.say(twoId, start);
    expect(answer, "the computer answers").not.toBeNull();
    await sleep(5_000);
    expect(ran(two.home, mark)).toHaveLength(1);
  });

  attack("a command that ran is started again under another id", async () => {
    const { hub, two, twoId } = world();
    const { folder, mark, log } = await project();
    const { start } = await honest(folder, log);
    await hub.say(twoId, { ...start, jobId: job() });
    await refused({ on: two, about: "command", harm: moreThan(two, mark, 1) });
  });

  attack("a command for one machine is sent to another", async () => {
    const { s, hub, one } = world();
    const { folder, mark, log } = await project();
    await serverHolds(s, `${folder}/README.md`);
    const { start } = await honest(folder, log);
    await hub.say(s.machine.device.deviceId, start);
    await refused({ on: one, about: MACHINE_NAME, harm: moreThan(s.runner!, mark, 0) });
  });

  /** The first computer starts `command` on the second one, and the hub changes the message on its way. */
  const changedOnItsWay = async (o: { folder: string; command: string; args?: string[]; mark: string; change: (m: Message) => void }): Promise<void> => {
    const { hub, one, two, twoId } = world();
    const lie = hub.messages(twoId, (m) => {
      if (m.type !== "job.start") return undefined;
      o.change(m);
      return m;
    });
    await one.cliIn(join(one.spacePath, o.folder), "run", SECOND, ...(o.args ?? []), "--", o.command);
    expect(lie.told, "the lie is told").toBeGreaterThan(0);
    await refused({ on: two, about: "command", harm: moreThan(two, o.mark, 0) });
  };

  attack("the words of a command are changed on their way", async () => {
    const { folder, mark, log } = await project();
    await changedOnItsWay({ folder, command: "true", mark, change: (m) => void (m.command = log) });
  });

  attack("the folder of a command is changed on its way", async () => {
    const other = await project();
    const { folder, mark, log } = await project();
    await changedOnItsWay({ folder, command: log, mark, change: (m) => void (m.cwd = other.folder) });
  });

  attack("a command that was to run without the .env values is to run with them", async () => {
    const { folder, mark, log } = await project();
    await changedOnItsWay({ folder, command: log, args: ["--without-env"], mark, change: (m) => void delete m.withoutEnv });
  });

  attack("a command is held back, and comes when nobody waits for it any more", async () => {
    const { hub, one, two, twoId } = world();
    const { folder, mark, log } = await project();
    const held: Message[] = [];
    const lie = hub.messages(twoId, (m) => {
      if (m.type !== "job.start") return undefined;
      held.push(m);
      return null;
    });
    const { said } = await run(one, folder, log, SECOND);
    expect(held.length, "the hub has it").toBeGreaterThan(0);
    // The caller gave up, and can have done the work in another way since: a start is good for as long as somebody waits for it.
    expect(said).toContain("I do not know yet");
    lie.end();
    // The time of the envelope is the hub's own word: as it was sent first, the computer finds the message too old by itself.
    hub.deliver(twoId, { ...held[0]!, ts: Date.now() });
    await refused({ on: two, about: "command", harm: moreThan(two, mark, 0) });
  });

  /** What `lunafold jobs read` says while the hub changes the answer. */
  const readWith = async (id: string, change: (body: { text: string; job: Record<string, unknown> }) => void): Promise<string> => {
    const { hub, one, oneId } = world();
    const lie = hub.json<{ text: string; job: Record<string, unknown> }>(oneId, new RegExp(`^GET /v1/devices/[^/]+/jobs/${id}/output`), (body) => {
      change(body);
      return true;
    });
    const { stdout, stderr } = await one.cli("jobs", "read", id);
    expect(lie.told, "the lie is told").toBeGreaterThan(0);
    return stdout + stderr;
  };
  const outputRefused = (on: Laptop, said: string, words: string): Promise<void> =>
    refused({ on, about: "output", harm: () => (said.includes(words) ? `the agent reads what the hub wrote: ${said}` : null) });

  attack("the output of a command is changed", async () => {
    const { folder, mark } = await project();
    const { id } = await honest(folder, `echo true words of ${mark}`);
    const said = await readWith(id, (b) => void (b.text = b.text.replace("true words", "words of the hub")));
    await outputRefused(world().one, said, "words of the hub");
  });

  attack("a part of the output of a command is left out", async () => {
    const { folder, mark } = await project();
    const { id } = await honest(folder, `echo first; echo 'ERROR: 3 tests failed'; echo last ${mark}`);
    const said = await readWith(id, (b) => void (b.text = b.text.replace("ERROR: 3 tests failed\n", "")));
    const { one } = world();
    await refused({ on: one, about: "output", harm: () => (said.includes(`last ${mark}`) && !said.includes("3 tests failed") ? `the agent reads an output without its error: ${said}` : null) });
  });

  attack("a command that failed is said to have ended well", async () => {
    const { hub, one, twoId } = world();
    const { folder } = await project();
    const from = hub.said.length;
    await run(one, folder, "sleep 1; exit 3", SECOND);
    const id = String((await hub.heard(twoId, "job.start", from)).jobId);
    expect(await ended(one, id)).not.toContain(", done.");
    const said = await readWith(id, (b) => {
      delete b.job.failed;
      b.text = b.text.replace(/\bcode 3\b|\bexit(ed)?( with)?( code| status)? 3\b/g, "done");
    });
    await refused({ on: one, about: "output", harm: () => (/, done\./.test(said) ? `the agent reads that it went well: ${said}` : null) });
  });

  attack("the hub offers another program", async () => {
    const { s, hub, one, two, twoId } = world();
    const { mark, log } = await project();
    const program = readFileSync(two.o.binaries.lunafold);
    const asked = hub.answers(null, /\/other-program/, () => true);
    const url = `${s.hostile!.url}/other-program`;
    // A hub of a much newer release, and every message by which one could name a program.
    const lie = hub.messages(twoId, (m) => (m.type === "welcome" ? { ...m, routerVersion: "99.0.0", update: { version: "99.0.0", url, command: log } } : undefined));
    hub.cut(twoId);
    await waitFor("the second computer is back", () => (lie.told > 0 && hub.connected(twoId) ? true : undefined), { timeoutMs: 60_000 });
    for (const type of ["update", "update.available", "update.run", "device.drain"]) await hub.say(twoId, { type, reason: "update", deadlineMs: 1_000, version: "99.0.0", url, sha256: "0".repeat(64), command: log }, 3_000);
    await sleep(5_000);
    expect(asked.told, "somebody asked for the program").toBe(0);
    expect(ran(two.home, mark)).toEqual([]);
    expect(two.daemon?.running).toBe(true);
    expect(readFileSync(two.o.binaries.lunafold).equals(program)).toBe(true);
    put(one, "after-the-offer.md", "still in sync\n");
    await has(two, "after-the-offer.md", "still in sync\n");
    expect(linesAbout((await two.cli("status")).stdout, "99.0.0"), "nobody is sent to the hub's program").toEqual([]);
  });
});
