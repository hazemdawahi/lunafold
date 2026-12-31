// What a hub in the wrong hands could do with commands (contracts/jobs.md §15): start one of its own, start an honest one again,
// on another machine, in another folder, with other words or after its owner ended it, and change what an agent reads of its
// output. The hub can change every byte that it passes on, the signed texts too, and sign with a key of its own.
// Every command here only writes a line into a log in the home folder of the machine that it runs on, or prints one.
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect } from "vitest";
import type { Signed, StartText } from "../../contracts/ts/src/index.ts";
import type { Message } from "../src/hostile-hub.ts";
import { ulid } from "../src/http.ts";
import { ended, listed, run, starts } from "../src/job.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { attack } from "./red.ts";
import { Stranger } from "./stranger.ts";
import { gate, has, hostileWorld, linesAbout, nothing, put, refused, SECOND, serverHas } from "./world.ts";

const job = (): string => `job_${ulid().toLowerCase()}`;
/** The same message with another text in its signed part. The signature stays, or is one of `by`. */
const rewritten = (m: Message, change: (text: StartText) => void, by?: Stranger): Message => {
  const signed = m.signed as Signed;
  const text = JSON.parse(signed.text) as StartText;
  change(text);
  return { ...m, jobId: text.job, signed: by === undefined ? { ...signed, text: JSON.stringify(text) } : by.signs("start", signed, JSON.stringify(text)) };
};

describe.skipIf(gate.binaries === null)("a hub that lies about commands", () => {
  const world = hostileWorld({ server: true });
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
    const { s, hub, two, oneId, twoId, ns } = world();
    const { folder, mark, log } = await project();
    // Without a signature, as every start was before there was a list, and with one of the hub's own key in the owner's name.
    await hub.say(twoId, { type: "job.start", jobId: job(), spaceId: ns, cwd: folder, command: log, seq: 0, from: { deviceId: oneId } });
    const { start } = await honest(folder, "true");
    await hub.say(twoId, rewritten(start, (t) => Object.assign(t, { job: job(), command: log, at: Date.now() }), await Stranger.make(s.boot.deploymentId)));
    await refused({ on: two, about: "command", harm: moreThan(two, mark, 0) });
  });

  attack("the hub starts a command of its own on a server", async () => {
    const { s, hub, server } = world();
    const { folder, mark, log } = await project();
    await serverHas(world(), `${folder}/README.md`);
    const { start } = await honest(folder, "true");
    await hub.say(server.id, rewritten(start, (t) => Object.assign(t, { job: job(), to: server.id, command: log, at: Date.now() }), await Stranger.make(s.boot.deploymentId)));
    await refused({ on: server.runner, about: "command", harm: moreThan(server.runner, mark, 0) });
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
    await hub.say(twoId, rewritten(start, (t) => void (t.job = job())));
    await refused({ on: two, about: "command", harm: moreThan(two, mark, 1) });
  });

  attack("a command for one machine is sent to another", async () => {
    const { hub, server } = world();
    const { folder, mark, log } = await project();
    await serverHas(world(), `${folder}/README.md`);
    const { start } = await honest(folder, log);
    await hub.say(server.id, start);
    await refused({ on: server.runner, about: "command", harm: moreThan(server.runner, mark, 0) });
  });

  /** The first computer starts `command` on the second one, and the hub changes the message on its way. */
  const changedOnItsWay = async (o: { folder: string; command: string; args?: string[]; mark: string; change: (text: StartText) => void }): Promise<void> => {
    const { hub, one, two, twoId } = world();
    const lie = hub.messages(twoId, (m) => (m.type === "job.start" ? rewritten(m, o.change) : undefined));
    await one.cliIn(join(one.spacePath, o.folder), "run", SECOND, ...(o.args ?? []), "--", o.command);
    expect(lie.told, "the lie is told").toBeGreaterThan(0);
    await refused({ on: two, about: "command", harm: moreThan(two, o.mark, 0) });
  };

  attack("the words of a command are changed on their way", async () => {
    const { folder, mark, log } = await project();
    await changedOnItsWay({ folder, command: "true", mark, change: (t) => void (t.command = log) });
  });

  attack("the folder of a command is changed on its way", async () => {
    const other = await project();
    const { folder, mark, log } = await project();
    await changedOnItsWay({ folder, command: log, mark, change: (t) => void (t.cwd = other.folder) });
  });

  attack("a command that was to run without the .env values is to run with them", async () => {
    const { folder, mark, log } = await project();
    await changedOnItsWay({ folder, command: log, args: ["--without-env"], mark, change: (t) => void delete t.withoutEnv });
  });

  attack("a command is held back, and comes after its owner ended it", async () => {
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
    expect(said).toContain("I do not know yet");
    lie.end();
    // The caller gave up, and may do the work in another way: he ends it first (jobs.md §15.8). The held start is a true one, and
    // still in its time.
    await one.cli("jobs", "stop", String(held[0]!.jobId));
    // The time of the envelope is the hub's own word: as it was sent first, the computer finds the message too old by itself.
    hub.deliver(twoId, { ...held[0]!, ts: Date.now() });
    await nothing(moreThan(two, mark, 0));
  });

  /** What `lunafold jobs read` says while the hub changes the machine's signed answer. */
  const readWith = async (id: string, change: (body: { text: string; job: Record<string, unknown> }) => void): Promise<string> => {
    const { hub, one, oneId } = world();
    await listed(one, new RegExp(id)); // else it asks every machine whether it has the command
    const lie = hub.json<{ answer?: Signed }>(oneId, new RegExp(`^GET /v1/devices/[^/]+/jobs/${id}/output`), ({ answer }) => {
      if (answer === undefined) return false;
      const text = JSON.parse(answer.text) as { result: { text: string; job: Record<string, unknown> } };
      change(text.result);
      answer.text = JSON.stringify(text);
      return true;
    });
    const { stdout, stderr } = await one.cli("jobs", "read", id);
    expect(lie.told, "the lie is told").toBeGreaterThan(0);
    return stdout + stderr;
  };
  /** Nothing of the answer is shown, and the one who reads hears why (jobs.md §15.8). */
  const NOT_SHOWN = `did not come from ${SECOND} as it was, so it is not shown.`;
  const outputRefused = (said: string, lie: string | null): void => {
    if (lie !== null) throw new Error(`it happened: ${lie}: ${said}`);
    expect(said.split("\n").filter((l) => l.includes(NOT_SHOWN)), "one line says so").toHaveLength(1);
  };

  attack("the output of a command is changed", async () => {
    const { folder, mark } = await project();
    const { id } = await honest(folder, `echo true words of ${mark}`);
    const said = await readWith(id, (b) => void (b.text = b.text.replace("true words", "words of the hub")));
    outputRefused(said, said.includes("words of the hub") ? "the agent reads what the hub wrote" : null);
  });

  attack("a part of the output of a command is left out", async () => {
    const { folder, mark } = await project();
    const { id } = await honest(folder, `echo first; echo 'ERROR: 3 tests failed'; echo last ${mark}`);
    const said = await readWith(id, (b) => void (b.text = b.text.replace("ERROR: 3 tests failed\n", "")));
    outputRefused(said, said.includes(`last ${mark}`) && !said.includes("3 tests failed") ? "the agent reads an output without its error" : null);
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
    outputRefused(said, /, done\./.test(said) ? "the agent reads that it went well" : null);
  });

  attack("the hub offers another program", async () => {
    const { s, hub, one, two, twoId } = world();
    const { mark, log } = await project();
    const program = readFileSync(two.program);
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
    expect(readFileSync(two.program).equals(program)).toBe(true);
    put(one, "after-the-offer.md", "still in sync\n");
    await has(two, "after-the-offer.md", "still in sync\n");
    expect(linesAbout((await two.cli("status")).stdout, "99.0.0"), "nobody is sent to the hub's program").toEqual([]);
  });
});
