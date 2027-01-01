// Chaos: the laptop's line is cut while a command is started on another computer (contracts/jobs.md §13.2, §14.3): while its files
// go up, while the request for the start goes out, and while its answer comes back, on the way to the hub or on the way from the
// machine that has it. The command begins once or not at all, and
// "I do not know yet" is said only while nobody can know.
//
// What this plays: a proxy on this computer throws bytes away or ends connections (lib/proxy.ts), and the laptop's programs run on.
// The laptop keeps its network card and its address, so it is no laptop that changes from one Wi-Fi to another.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { beforeAll, describe, expect, it } from "vitest";
import type { Binaries } from "../src/binaries.ts";
import type { Laptop } from "../src/instances.ts";
import { McpClient } from "../src/mcp-client.ts";
import { harnessEnv } from "../src/paths.ts";
import { sha256 } from "../src/scenario.ts";
import { scenarioGate } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { begins, computer, Job, losesTheStart, MIB, newData, NOT_KNOWN, NOTHING, project, secondComputer, type Place } from "./lib/jobs-line.ts";
import { useNetworkRig } from "./lib/network-stack.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const FILES = 3;
const FILE = 4 * MIB;

if (gate.binaries === null) it.skip(`jobs and a cut line wait for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(gate.binaries === null)("played: the laptop's line is cut while a command is started (a proxy cuts it)", () => {
  const rig = useNetworkRig(env, gate.binaries as Binaries);
  let laptop: Laptop;
  let on: Place;
  beforeAll(async () => {
    const s = rig().stack;
    laptop = s.laptop!;
    on = computer(await secondComputer(s, rig().phoneProxy.httpsUrl())); // no phone here: the second computer has its line
  });

  it.each([
    { how: "its connections end, and none begins for 10 s", tag: "up-reset", ms: 10_000 },
    { how: "nothing comes through for 45 s, and nobody says so", tag: "up-silent", ms: 45_000 },
  ])("while the files go up, $how: the command begins once, with all of them", async ({ tag, ms }) => {
    const { laptopProxy } = rig();
    await project(laptop, tag, on);
    const agent = await McpClient.start(laptop, join(laptop.spacePath, tag));
    const up = () => laptopProxy.links().reduce((n, l) => n + l.bytes.up, 0);
    const before = up();
    laptopProxy.slow(500_000, "up");
    const data = newData(laptop, tag, FILES, FILE);
    const job = new Job(agent, laptop, on, tag, tag, 5);
    await waitFor("a part of the files is on its way", () => (up() - before > 2 * MIB ? true : undefined), { timeoutMs: 60_000, intervalMs: 20 });
    if (tag === "up-reset") {
      laptopProxy.setAccept("refuse");
      expect(laptopProxy.reset().length).toBeGreaterThan(0);
    } else expect(laptopProxy.partition().length).toBeGreaterThan(0);
    expect(up() - before, "cut before all of it went up").toBeLessThan(FILES * FILE);
    await sleep(ms);
    expect(begins(on, tag), "nothing begins without the files").toEqual([]);
    laptopProxy.heal();

    await job.began();
    const all = await job.until("it is over", (t) => t.includes("ended"));
    for (const [rel, hash] of data) {
      expect(all, "what the command saw at its first moment").toContain(`${rel} has ${FILE} bytes`);
      expect(sha256(readFileSync(join(on.root, tag, rel)))).toBe(hash);
    }
    expect(job.said.join("\n"), "the start did not go out yet, so it is known").not.toContain(NOT_KNOWN);
    await job.endsWell();
    await agent.close();
  }, 300_000);

  it.each([
    { what: "the request for the start", tag: "put-lost", dir: "up" },
    { what: "the answer to it", tag: "answer-lost", dir: "down" },
  ] as const)("$what gets lost once: it is asked again, and the command begins once", async ({ tag, dir }) => {
    const { stack, laptopProxy } = rig();
    const [{ job, lost }] = (await losesTheStart(stack, on, laptopProxy, [{ tag, dir }])) as [{ job: Job; lost: () => number }];
    if (dir === "down") await job.began(60_000); // it runs there, and the laptop does not hear of it
    expect(await job.answered, "the second try could be answered").not.toContain(NOT_KNOWN);
    await job.until("the second try is answered", (t) => t.includes("runs on") || t.includes("ended"));
    expect(lost(), "bytes of the start that got lost").toBeGreaterThan(0);
    laptopProxy.heal();
    await job.endsWell();
    await job.agent.close();
  }, 180_000);

  it("the machine has the start, and its answer gets lost on its own line: nobody says that nothing was started, and the command runs once", async () => {
    const { phoneProxy } = rig();
    const tag = "machine-answer";
    await project(laptop, tag, on);
    const agent = await McpClient.start(laptop, join(laptop.spacePath, tag));
    // Its open connections let the start in and nothing out. Then nothing comes in either, as on a real line, whose sender stops when nobody
    // says that it arrived. The machine gives them up after 30 s and opens new ones.
    const cut = new Set(phoneProxy.setFlow("up", { mode: "drop" }, { future: false }));
    expect(cut.size).toBeGreaterThan(0);
    const job = new Job(agent, laptop, on, tag, tag, 40);
    await job.began();
    phoneProxy.setFlow("down", { mode: "drop" }, { future: false, filter: (l) => cut.has(l.id) });
    // `run` answers after 45 s at the latest, and by then the machine may have no new line yet: "I do not know yet" is true then.
    await job.until("the machine could answer", (t) => t.includes("runs on") || t.includes("ended"));
    expect(phoneProxy.links().filter((l) => cut.has(l.id)).reduce((n, l) => n + l.dropped.up, 0), "bytes of the machine that got lost").toBeGreaterThan(0);
    await job.endsWell();
    expect(job.said.join("\n")).not.toContain(NOTHING);
    await agent.close();
  }, 300_000);

  it("both get lost for longer than a minute: nobody knows, and says so; then the one that never arrived is said not to run, and the other one ran once", async () => {
    const { stack, laptopProxy } = rig();
    const starts = await losesTheStart(stack, on, laptopProxy, [{ tag: "put-long", dir: "up" }, { tag: "answer-long", dir: "down" }]);
    laptopProxy.setAccept("hang"); // the background program keeps the connections that it has
    const [put, answer] = starts.map((x) => x.job) as [Job, Job];
    const sentAt = await answer.began(60_000);
    const words = await Promise.all([put.answered, answer.answered]);
    for (const w of words) expect(w).toContain(`${NOT_KNOWN} if ${on.name} has your command`);
    await sleep(Math.max(0, sentAt + 80_000 - Date.now()));
    for (const j of [put, answer]) expect(await j.read(), "still nobody can know").toMatch(new RegExp(`${NOT_KNOWN}|This computer has no connection to your hub`));
    expect(begins(on, "put-long"), "it never arrived").toEqual([]);
    for (const { lost } of starts) expect(lost(), "bytes of the start that got lost").toBeGreaterThan(0);
    laptopProxy.heal();

    // For a moment the tools still say that there is no connection, and then what the machine says.
    // A signed start holds for ten minutes (jobs.md §15.8), so until then its owner ends it before he starts it again.
    await put.until("the machine does not have it yet", (t) => t.includes(`${on.name} does not have it yet`) && t.includes("It can still come until"));
    expect((await put.agent.call("stop_job", { id: put.id })).text).toContain(`${on.name} never got it. ${NOTHING}. You can start it again.`);
    await answer.endsWell();
    expect(begins(on, "put-long"), "and it does not begin later").toEqual([]);
    const second = new Job(put.agent, laptop, on, "put-long", "put-long-again", 3);
    await second.answered;
    await second.endsWell();
    expect(begins(on, "put-long")).toEqual([]);
    for (const j of [put, answer]) await j.agent.close();
  }, 300_000);
});
