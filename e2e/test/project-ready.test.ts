// A server gets a project ready by itself before the agent has the first message (contracts/environment.md §10), through the
// real hub, daemon and runner with the fake agent. The runner fetches Node from a stand-in for nodejs.org and the packages
// from a stand-in registry (src/downloads.ts), so its real npm really installs them, as this Mac's or CI's user. A yes on
// the computer gives a project its values, one card its packages; the chat says in two events what goes on; the agent's
// first command finds the Node, the package and the value. A second session there says and fetches nothing. A session from
// a terminal that moves between two replies asks once and then gets its packages. A reply that is cut on the computer waits
// for them before it goes on, and where the agent itself trusts the folder nobody is asked. A Stop ends the wait and not the
// work. Without a network the message goes to the agent all the same, after one line with the reason. A server that loses its
// power in the wait takes no message along: the computer gets it, once. The computer's folder is the same after it all, byte
// for byte. And a server that its owner stops in the wait goes off at once: every message is there for its next start.
//
// While Lunafold runs no sessions of its own the first command in a project brings what the first session brought, and a start
// waits where a message waited: for the same yes and the same packages, with the same end when the server goes.
//
// Databases are tried on Linux with the real ones: machine/test/projects, and the Go tests of projectenv/services.
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { Downloads } from "../src/downloads.ts";
import { HttpError } from "../src/http.ts";
import { idle, OTHER, OtherAgent } from "../src/other-agent.ts";
import { ownServer } from "../src/own-server.ts";
import { harnessEnv } from "../src/paths.ts";
import type { CanonicalEvent, Phone, SessionSummary, TrustCard } from "../src/phone.ts";
import { sessionsOn } from "../src/position.ts";
import { ManagedProcess } from "../src/proc.ts";
import { eventsOf, findTranscript, localTree, step } from "../src/scenario.ts";
import { serverIsUp } from "../src/server-holds.ts";
import { startStack } from "../src/stack.ts";
import { FAKE_TUI_ENV } from "../src/stubs.ts";
import { listed, run, runs, takesJobs } from "../src/job.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;
/** A real npm on a slow machine. */
const READY_MS = 180_000;
const TUI_READY = "lunafold e2e: fake claude TUI on session";
const SECRET = "e2e-shop-secret-1";
/** The project's own package and Node, as the agent's shell finds them. */
const says = (name: string) => `fake:run node -p "'node ' + process.versions.node + ' says ' + require('${name}')"`;

/** What a test asks the phone: a session that began, its card, and what stands in its chat. */
const through = (phone: Phone) => {
  const settled = (requestId: string, asks: boolean) =>
    waitFor(`the ${asks ? "card" : "session"} of ${requestId}`, async (seen) => {
      const r = await phone.sessionRequest(requestId);
      seen.value = r;
      if (r.state === "failed" || (!asks && r.pausedReason === "trust_needed")) throw new Error(`the session did not start: ${JSON.stringify(r)}`);
      return (asks ? r.pausedReason === "trust_needed" : r.state === "created") ? r : undefined;
    }, { timeoutMs: 120_000 });
  const created = async (requestId: string) => (await settled(requestId, false)).sessionId!;
  /** The yes to a folder that asks only about its packages. */
  const trusted = async (requestId: string) => {
    const { trust } = await settled(requestId, true);
    expect(trust!.groups).toEqual([{ group: "setup", count: 1, names: ["npm"] }]);
    await phone.trustRequest(requestId, trust!);
    return created(requestId);
  };
  const event = (sessionId: string, what: string, is: (e: CanonicalEvent) => boolean, timeoutMs = READY_MS) =>
    waitFor(what, async (seen) => {
      const events = await phone.allEvents(sessionId);
      seen.value = events.map((e) => e.eventKey);
      return events.find(is);
    }, { timeoutMs });
  const ended = (sessionId: string, turnId: unknown) => event(sessionId, "the reply's end", (e) => e.type === "turn.ended" && e.data.turnId === turnId);
  /** The reply whose message only waits, by its words. */
  const waiting = (sessionId: string, words: string) =>
    event(sessionId, "the reply that waits", (e) => e.type === "turn.started" && e.data.waits !== undefined && (e.data.prompt as { text: string }[])[0]!.text.includes(words));
  return { settled, created, trusted, event, ended, waiting };
};

if (gate.binaries === null) {
  it.skip(`a project that is ready on a server waits for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("a server gets a project ready before the first message", () => {
  let downloads: Downloads | null = null;
  const stack = useStack(async () => {
    downloads = await Downloads.start(join(env.stateDir, `downloads-${process.pid}`));
    return startStack({ env, binaries: gate.binaries, runnerEnv: { LUNAFOLD_TEST_PROJECT_URL: downloads.url } });
  });
  afterAll(async () => await downloads?.stop());

  it.runIf(sessionsOn)("once for a project, in every way a session comes there, and changes nothing on the computer", async () => {
    const s = stack();
    const { laptop, runner, phone } = s;
    const from = downloads;
    if (laptop === null || runner === null || from === null) throw new Error("the stack has no devices");
    const { spaceId } = s.space;
    const laptopId = s.boot.laptop.device.deviceId;
    const machineId = s.machine.device.deviceId;
    const here = (...p: string[]) => join(laptop.spacePath, ...p);
    const there = (...p: string[]) => join(runner.spaceRoot(s.space.davName), ...p);

    /** The computer's files as this test wrote them, and the check that nothing else did. */
    let mine = localTree(laptop.spacePath);
    const write = (files: Record<string, string>) => {
      expect(localTree(laptop.spacePath)).toEqual(mine);
      for (const [path, text] of Object.entries(files)) {
        mkdirSync(dirname(here(path)), { recursive: true });
        writeFileSync(here(path), text);
      }
      mine = localTree(laptop.spacePath);
    };
    const project = (name: string, files: Record<string, string>) => {
      execFileSync("git", ["init", "-q", "--template=", here(name)]);
      mine = localTree(laptop.spacePath);
      write(Object.fromEntries(Object.entries({ ".gitignore": "node_modules/\n.env\n", ...files }).map(([path, text]) => [`${name}/${path}`, text])));
    };
    const onServer = (path: string, text: string) =>
      waitFor(`${path} on the server`, () => (existsSync(there(path)) && readFileSync(there(path), "utf8") === text ? true : undefined), { timeoutMs: SYNC_MS });

    /** Its project gets one more package on the computer, and the server has the files. */
    const grows = async (name: string, pack: string, word: string) => {
      const next = Object.fromEntries(Object.entries(from.project(pack, word)).map(([path, text]) => [`${name}/${path}`, text]));
      write(next);
      for (const [path, text] of Object.entries(next)) await onServer(path, text);
    };

    const { settled, created, trusted, event, ended, waiting } = through(phone);
    const start = (cwd: string, prompt: string, deviceId = machineId) => phone.createSession(spaceId, prompt, cwd, undefined, deviceId);
    /** The lines about the project, in the order of the chat: which, title and description. */
    const lines = async (sessionId: string) =>
      (await phone.allEvents(sessionId))
        .filter((e) => e.eventKey.startsWith("notice:ready:"))
        .map((e) => {
          const { title, description } = e.data.update as { title: string; description: string };
          return [e.eventKey.split(":").at(-1), title, description];
        });
    const readyLines = (name: string) => [
      ["begin", `Getting ${name} ready`, "Node, packages (npm)"],
      ["end", `${name} is ready`, expect.stringMatching(/^It took \d+ s\.$/)],
    ];
    const begins = (sessionId: string, name: string) =>
      event(sessionId, `the line that ${name} gets ready`, (e) => /^notice:ready:.+:begin$/.test(e.eventKey) && (e.data.update as { title: string }).title === `Getting ${name} ready`);
    const didSay = (sessionId: string, word: string) =>
      waitFor(`the agent's shell on the server says ${word}`, () => {
        const transcript = findTranscript(runner.claudeConfigDir, sessionId);
        return transcript !== null && readFileSync(transcript, "utf8").includes(`node ${process.versions.node} says ${word}`) ? readFileSync(transcript, "utf8") : undefined;
      }, { timeoutMs: SYNC_MS });

    await step("projects on the computer", "A1 sync", async () => {
      project("plain", { "README.md": "plain\n" });
      project("shop", { ...from.project("tidy", "tidy-one"), ".env": `API_KEY=${SECRET}\n` });
      for (const name of ["terminal", "cut", "stopped", "offline", "power"]) project(name, from.project(`${name}-pack`, `${name}-one`));
      await phone.machineAction("start", {}, [200, 202]);
      await waitFor("the values of shop at the hub", async () => ((await phone.values()).files.some((f) => f.root === "shop") ? true : undefined), { timeoutMs: SYNC_MS });
      await onServer("offline/package.json", readFileSync(here("offline/package.json"), "utf8"));
      // By itself npm tries for 70 seconds before it gives up, and Lunafold calls it twice. This file never syncs (state.md §10.3).
      writeFileSync(there("offline/.npmrc"), "fetch-retries=0\n");
    });

    await step("a project without any known file starts as before", "no item, no line (environment.md §10)", async () => {
      const sessionId = await created((await start("plain", "fake:echo hello")).requestId);
      await event(sessionId, "the reply's end", (e) => e.type === "turn.ended");
      expect(await lines(sessionId)).toEqual([]);
      expect(from.asked).toEqual([]);
    });

    await step("a first start: the values allowed on the computer, one card for the packages, the lines, and the agent finds Node, the package and the value", "values.md §12.5, group setup, the gate of the engine, projectenv (environment.md §10.1 to §10.5)", async () => {
      await laptop.yesTo(/Everything that runs on \S+ can read them\./, "values", "allow", s.machine.device.name, "shop");
      await waitFor("the value on the server", () => (existsSync(there("shop/.env")) && readFileSync(there("shop/.env"), "utf8").includes(SECRET) ? true : undefined), { timeoutMs: SYNC_MS });
      from.hold();
      const { requestId } = await start("shop", `${says("tidy")}\nfake:quote .env`);
      const { trust } = await settled(requestId, true);
      expect(trust!.groups, "values ask nothing on the page (values.md §12.1)").toEqual([{ group: "setup", count: 1, names: ["npm"] }]);
      expect(from.asked, "nothing before the yes").toEqual([]);
      await phone.trustRequest(requestId, trust!);
      const sessionId = await created(requestId);
      const line = await begins(sessionId, "shop");
      const events = await phone.allEvents(sessionId);
      expect(eventsOf(events, "turn.started")[0]!.seq, "the owner's words stand above the line").toBeLessThan(line.seq);
      expect(events.some((e) => e.eventKey.startsWith("tool:")), "the agent has nothing yet").toBe(false);
      from.letGo();
      const said = await didSay(sessionId, "tidy-one");
      expect(said).toContain(SECRET);
      await event(sessionId, "the reply's end", (e) => e.type === "turn.ended");
      expect(await lines(sessionId)).toEqual(readyLines("shop"));
    });

    await step("a second session there: no card, no line, nothing fetched", "the runner's memory of a project (environment.md §10.2)", async () => {
      const before = from.asked.length;
      const sessionId = await created((await start("shop", says("tidy"))).requestId);
      await didSay(sessionId, "tidy-one");
      expect(await lines(sessionId)).toEqual([]);
      expect(from.asked.slice(before)).toEqual([]);
    });

    await step("a session from a terminal moves between two replies: its next message asks once, then waits for the packages", "run-on of a session at rest, session.trust_needed (agents.md §3.9), the gate", async () => {
      const sessionId = await created((await start("terminal", "fake:echo hello from the computer", laptopId)).requestId);
      const atRest = (kind: string) =>
        waitFor(`the session at rest, ${kind}`, async (seen) => {
          const x = await phone.session(sessionId);
          seen.value = x;
          return x.state === "idle" && x.kind === kind && x.where === "laptop" && eventsOf(await phone.allEvents(sessionId), "turn.ended").length > 0 ? true : undefined;
        }, { timeoutMs: SYNC_MS });
      await event(sessionId, "the first reply's end", (e) => e.type === "turn.ended");
      const log = join(s.logsDir, "wrapper.log");
      const terminal = new ManagedProcess("wrapper", {
        command: gate.binaries!.lunafold,
        args: ["claude", "--resume", sessionId],
        env: { ...laptop.env(), [FAKE_TUI_ENV]: gate.binaries!.lunafold },
        cwd: here("terminal"),
        logFile: log,
      });
      try {
        await waitFor("claude in the terminal", () => (existsSync(log) && readFileSync(log, "utf8").includes(TUI_READY) ? true : undefined), { timeoutMs: SYNC_MS });
        await atRest("tui");
        await phone.runOn(sessionId, machineId);
        from.hold();
        await waitFor("the hub takes the prompt (no open_in_terminal)", async (seen) => {
          try {
            return await phone.prompt(sessionId, says("terminal-pack"));
          } catch (err) {
            if (!(err instanceof HttpError) || err.status !== 409) throw err;
            seen.value = err.message;
            return undefined;
          }
        }, { timeoutMs: SYNC_MS });
        const asks = await waitFor("the card in the chat", async (seen) => {
          const x = await phone.session(sessionId);
          seen.value = x;
          return x.pausedReason === "trust_needed" ? x : undefined;
        }, { timeoutMs: SYNC_MS });
        expect((asks.trust as TrustCard).groups).toEqual([{ group: "setup", count: 1, names: ["npm"] }]);
        await phone.trustSession(sessionId, asks.trust as TrustCard);
        await begins(sessionId, "terminal");
        from.letGo();
        await didSay(sessionId, "terminal-one");
        expect(await lines(sessionId)).toEqual(readyLines("terminal"));
      } finally {
        from.letGo();
        await terminal.stop({ graceMs: 5_000 });
      }
    });

    await step("a reply that is cut on the computer goes on at the server once the packages are there", "lease.granted with a continuation, the gate before the agent starts (environment.md §10.1)", async () => {
      // Claude Code trusts this folder on the computer, and that came along: so nobody is asked (environment.md §10.4).
      laptop.trustInClaude(here("cut"));
      const settings = join(runner.home, ".claude.json");
      await waitFor("the agent's own trust on the server", () => {
        const { projects = {} } = (existsSync(settings) ? JSON.parse(readFileSync(settings, "utf8")) : {}) as { projects?: Record<string, { hasTrustDialogAccepted?: boolean }> };
        return projects[there("cut")]?.hasTrustDialogAccepted === true ? true : undefined;
      }, { timeoutMs: SYNC_MS });
      const sessionId = await created((await start("cut", "fake:sleep 120000", laptopId)).requestId);
      const reply = await event(sessionId, "the reply on the computer", (e) => e.type === "turn.started");
      expect(reply.deviceId).toBe(laptopId);
      from.hold();
      await phone.runOn(sessionId, machineId, "now");
      const line = await begins(sessionId, "cut");
      expect([line.deviceId, line.eventKey]).toEqual([machineId, expect.stringMatching(/^notice:ready:e\d+:begin$/)]);
      from.letGo();
      const goesOn = await event(sessionId, "the reply goes on", (e) => e.type === "turn.started" && e.deviceId === machineId);
      expect(goesOn.data.source).toBe("continuation");
      const done = (await phone.allEvents(sessionId)).find((e) => /^notice:ready:.+:end$/.test(e.eventKey))!;
      expect(done.seq, "after the project was ready").toBeLessThan(goesOn.seq);
      await ended(sessionId, goesOn.data.turnId);
      await phone.prompt(sessionId, says("cut-pack"));
      await didSay(sessionId, "cut-one");
      expect(await lines(sessionId), "one wait for the move, none for the message after it").toEqual(readyLines("cut"));
    });

    await step("Stop ends the wait and not the work", "session.cancel in the wait; a session's first message reaches its agent's file first (environment.md §10.1)", async () => {
      from.hold();
      const sessionId = await trusted((await start("stopped", says("stopped-pack"))).requestId);
      await begins(sessionId, "stopped");
      const reply = await event(sessionId, "the reply", (e) => e.type === "turn.started");
      const at = Date.now();
      await phone.web("POST", `/v1/sessions/${sessionId}/cancel`, {});
      const end = await ended(sessionId, reply.data.turnId);
      expect(Date.now() - at, "it does not wait for the packages").toBeLessThan(DEFAULTS.acpCancelWaitMs + 20_000);
      expect(["cancelled", "end_turn"], "the message reached the agent, which may have answered it by then").toContain(end.data.stopReason);
      expect((await lines(sessionId)).map(([which]) => which)).toEqual(["begin"]);
      expect(existsSync(there("stopped/node_modules/stopped-pack/index.js"))).toBe(false);
      from.letGo();
      await waitFor("the packages, with no session that waits", () => (existsSync(there("stopped/node_modules/stopped-pack/index.js")) ? true : undefined), { timeoutMs: READY_MS });
      await phone.prompt(sessionId, says("stopped-pack"));
      await didSay(sessionId, "stopped-one");
      // Only the first message of a session has to reach its agent: a later one is taken back whole.
      await grows("stopped", "stopped-more", "stopped-two");
      from.hold();
      await phone.prompt(sessionId, "fake:echo words that were taken back");
      const { turnId } = (await waiting(sessionId, "words that were taken back")).data;
      await phone.web("POST", `/v1/sessions/${sessionId}/cancel`, {});
      expect((await ended(sessionId, turnId)).data.stopReason).toBe("cancelled");
      from.letGo();
      await phone.prompt(sessionId, says("stopped-more"));
      expect(await didSay(sessionId, "stopped-two")).not.toContain("words that were taken back");
    });

    await step("without a network the agent gets the message all the same, after one line with the reason", "a step that failed (environment.md §10.3)", async () => {
      from.cut(true);
      const sessionId = await trusted((await start("offline", "fake:run ls package.json")).requestId);
      const reply = await event(sessionId, "the reply", (e) => e.type === "turn.started");
      await ended(sessionId, reply.data.turnId);
      const said = await lines(sessionId);
      expect(said.at(-1)).toEqual(["end", "offline is ready, but for one thing", expect.stringMatching(/^Packages \(npm\): .+ The agent knows\.$/)]);
      expect(said.length).toBeLessThanOrEqual(2);
      from.cut(false);
    });

    await step("a server that loses its power in the wait takes no message along: the computer gets it, once", "the message stays in the hub's queue until its agent gets it (environment.md §10.1)", async () => {
      const sessionId = await trusted((await start("power", "fake:echo hello")).requestId);
      await event(sessionId, "the first reply's end", (e) => e.type === "turn.ended");
      await grows("power", "power-pack", "power-two");
      from.hold();
      await phone.prompt(sessionId, "fake:echo the words that matter");
      const waits = await waiting(sessionId, "the words that matter");
      s.provider!.current!.killGroup("SIGKILL");
      await phone.runOn(sessionId, laptopId, "now");
      const reply = await event(sessionId, "the reply on the computer", (e) => e.type === "turn.started" && e.deviceId === laptopId && e.seq > waits.seq);
      expect(reply.data.source, "the message itself, and not a reply to go on with").toBe("viewer");
      await ended(sessionId, reply.data.turnId);
      const told = readFileSync(findTranscript(laptop.claudeConfigDir, sessionId)!, "utf8").split("\n").filter((record) => record.includes('"role":"user"'));
      expect(told.filter((record) => record.includes("the words that matter"))).toHaveLength(1);
      expect(told).toHaveLength(2);
      from.letGo();
    });

    await step("nothing of it is on the computer or at the hub", "node_modules never syncs (state.md)", async () => {
      expect(localTree(laptop.spacePath)).toEqual(mine);
      expect(["shop", "terminal", "cut", "stopped", "offline", "power"].filter((name) => existsSync(here(name, "node_modules")))).toEqual([]);
      expect([...(await phone.tree(spaceId)).keys()].filter((path) => path.includes("node_modules"))).toEqual([]);
      expect(readFileSync(join(s.logsDir, "runner.log"), "utf8")).not.toContain(SECRET);
    });
  }, 1_200_000);

  it.skipIf(sessionsOn)("once for a project, by the first command there, and changes nothing on the computer", async () => {
    const s = stack();
    const { laptop, runner, phone } = s;
    const from = downloads;
    if (laptop === null || runner === null || from === null) throw new Error("the stack has no devices");
    const here = (...p: string[]) => join(laptop.spacePath, ...p);
    const there = (...p: string[]) => join(runner.spaceRoot(s.space.davName), ...p);
    const project = (name: string, files: Record<string, string>) => {
      execFileSync("git", ["init", "-q", "--template=", here(name)]);
      for (const [path, text] of Object.entries({ ".gitignore": "node_modules/\n.env\nbegan\n", ...files })) writeFileSync(here(name, path), text);
    };
    /** The project's own package and Node, as a command finds them. It notes in the project's own folder there that it began. */
    const uses = (pack: string) => `echo began >> began && node -p "'node ' + process.versions.node + ' says ' + require('${pack}')"`;
    const began = (name: string): number => (existsSync(there(name, "began")) ? readFileSync(there(name, "began"), "utf8").split("\n").length - 1 : 0);
    const node = `node ${process.versions.node} says`;
    /** npm waits for a package that nobody hands out yet. */
    const installs = () => waitFor("the install waits for its download", () => (from.waiting > 0 ? true : undefined), { timeoutMs: READY_MS });

    await step("projects on the computer", "A1 sync", async () => {
      project("plain", { "README.md": "plain\n" });
      project("shop", { ...from.project("tidy", "tidy-one"), ".env": `API_KEY=${SECRET}\n` });
      for (const name of ["stopped", "power"]) project(name, from.project(`${name}-pack`, `${name}-one`));
      project("offline", { "README.md": "offline\n" });
      await waitFor("the values of shop at the hub", async () => ((await phone.values()).files.some((f) => f.root === "shop") ? true : undefined), { timeoutMs: SYNC_MS });
      await takesJobs(s, "offline/README.md"); // a first command, while there is nothing to install
      // By itself npm tries for 70 seconds before it gives up, and Lunafold calls it twice. This file never syncs (state.md §10.3).
      writeFileSync(there("offline/.npmrc"), "fetch-retries=0\n");
      for (const [path, text] of Object.entries(from.project("offline-pack", "offline-one"))) writeFileSync(here("offline", path), text);
    });
    const mine = localTree(laptop.spacePath);

    await step("a project without any known file starts at once", "no item (environment.md §10)", async () => {
      expect(await runs(laptop, "plain", "echo hello")).toContain("hello");
      expect(from.asked).toEqual([]);
    });

    await step("a first start: one yes, and the command finds Node, the package and the value", "the steps env and setup (jobs.md §13.4), projectenv", async () => {
      from.hold();
      const first = runs(laptop, "shop", `. ./.env && [ -n "$API_KEY" ] && echo the value is there && ${uses("tidy")}`);
      first.catch(() => {}); // it is awaited below
      await listed(laptop, /needs your yes for the \.env values/);
      expect(from.asked, "nothing before the yes").toEqual([]);
      await laptop.yesTo(/Everything that runs on \S+ can read them\./, "values", "allow", s.machine.device.name, "shop");
      await installs();
      expect([readFileSync(there("shop/.env"), "utf8").includes(SECRET), began("shop")], "its value came, and the command waits for the packages").toEqual([true, 0]);
      from.letGo();
      const said = await first;
      expect(said).toContain("the value is there");
      expect(said).toContain(`${node} tidy-one`);
      expect(began("shop")).toBe(1);
    });

    await step("a second command there: no question, nothing fetched", "the runner's memory of a project (environment.md §10.2)", async () => {
      const before = from.asked.length;
      expect(await runs(laptop, "shop", uses("tidy"))).toContain(`${node} tidy-one`);
      expect(from.asked.slice(before)).toEqual([]);
    });

    await step("a start that is ended while it waits never begins, and the next one has the packages", "job.stop (jobs.md §13.6)", async () => {
      from.hold();
      const taken = run(laptop, "stopped", uses("stopped-pack"));
      await installs();
      const id = /\((job_\w+)\): getting ready/.exec(await listed(laptop, /getting ready/))![1]!;
      await laptop.cliOk("jobs", "stop", id);
      const { code, said } = await taken;
      expect(code, said).not.toBe(0);
      expect(began("stopped")).toBe(0);
      from.letGo();
      expect(await runs(laptop, "stopped", uses("stopped-pack"))).toContain(`${node} stopped-one`);
      expect(began("stopped"), "the one that was taken back never began").toBe(1);
    });

    await step("without a network nothing is started, and the person reads why; with one the next start works", "a step that failed (jobs.md §13.4)", async () => {
      from.cut(true);
      const { code, said } = await run(laptop, "offline", uses("offline-pack"));
      expect(code, said).toBe(1);
      expect(said).toMatch(/Nothing was started: .*npm/s);
      expect(began("offline")).toBe(0);
      from.cut(false);
      expect(await runs(laptop, "offline", uses("offline-pack"))).toContain(`${node} offline-one`);
      expect(began("offline")).toBe(1);
    });

    await step("a server whose program dies in the wait starts the command after it, once", "the note of a start (jobs.md §13.3, §13.6)", async () => {
      from.hold();
      const waits = runs(laptop, "power", uses("power-pack"));
      waits.catch(() => {});
      await installs();
      s.provider!.current!.killGroup("SIGKILL");
      await waitFor("the hub has seen that it is away", async () => ((await phone.machine()).state !== "ready" ? true : undefined), { timeoutMs: SYNC_MS });
      from.letGo();
      await takesJobs(s, "power/package.json");
      expect(await waits).toContain(`${node} power-one`);
      expect(began("power")).toBe(1);
    });

    await step("nothing of it is on the computer or at the hub", "node_modules never syncs (state.md)", async () => {
      expect(localTree(laptop.spacePath)).toEqual(mine);
      expect(["shop", "stopped", "offline", "power"].filter((name) => existsSync(here(name, "node_modules")))).toEqual([]);
      expect([...(await phone.tree(s.space.spaceId)).keys()].filter((path) => path.includes("node_modules"))).toEqual([]);
      expect(readFileSync(join(s.logsDir, "runner.log"), "utf8")).not.toContain(SECRET);
    });
  }, 1_200_000);
});

// The two promises meet: a message waits until its project is ready, and a stop ends no reply and keeps every message.
describe.skipIf(gate.binaries === null)("a server that the owner stops while it gets projects ready", () => {
  let downloads: Downloads | null = null;
  const t = ownServer(
    useStack(async () => {
      downloads = await Downloads.start(join(env.stateDir, `downloads-off-${process.pid}`));
      return startStack({ env, binaries: gate.binaries, ownServer: { provider: "aws" }, runnerEnv: { LUNAFOLD_TEST_PROJECT_URL: downloads.url } });
    }),
  );
  afterAll(async () => await downloads?.stop());

  it.skipIf(sessionsOn)("goes off without the packages, and what waited for them never begins later by itself", async () => {
    const { s, phone, laptop, machineId, root } = t.parts();
    const from = downloads!;
    mkdirSync(join(laptop.spacePath, "fresh"));
    for (const [path, text] of Object.entries({ ".gitignore": "node_modules/\nbegan\n", ...from.project("fresh-pack", "fresh-one") })) writeFileSync(join(laptop.spacePath, "fresh", path), text);
    await t.ready();
    await serverIsUp(s); // the command below is the first one there, and brings the project
    const command = `echo began >> began && node -p "'node ' + process.versions.node + ' says ' + require('fresh-pack')"`;
    const began = () => (existsSync(join(root, "fresh/began")) ? readFileSync(join(root, "fresh/began"), "utf8") : "");

    from.hold();
    const waits = run(laptop, "fresh", command);
    await waitFor("the install waits for its download", () => (from.waiting > 0 ? true : undefined), { timeoutMs: READY_MS });
    await step("Stop", "a start that waits is no program (power.md §11.5), and ends with the server (jobs.md §13.6)", async () => {
      const tapped = Date.now();
      expect((await phone.stopServer(machineId)).body.power).toMatchObject({ state: "stopping" });
      const off = await t.power("the server is off", (p) => p.state === "off");
      expect(off.left).toBeUndefined();
      expect(Date.now() - tapped, "nobody waits for the packages").toBeLessThan(60_000);
      const { code, said } = await waits;
      expect(code, said).toBe(1);
      expect(said).toContain("Nothing was started");
    });
    await step("Start", "projectenv after a stop in the middle of an install (environment.md §10.2)", async () => {
      from.letGo();
      await phone.stepUp();
      await phone.startServer(machineId);
      await t.power("the server is on", (p) => p.state === "on");
      await takesJobs(s, "fresh/package.json");
      expect(await runs(laptop, "fresh", command)).toContain(`node ${process.versions.node} says fresh-one`);
      expect(began(), "the one from before the stop never began").toBe("began\n");
    });
  }, 600_000);

  it.runIf(sessionsOn)("goes off without the packages, and gives every message to its agent once after the next start", async () => {
    const { s, phone, laptop, machineId, root } = t.parts();
    const from = downloads!;
    const { trusted, ended, event, waiting } = through(phone);
    const start = (cwd: string, prompt: string) => phone.createSession(s.space.spaceId, prompt, cwd, undefined, machineId);
    const put = async (name: string, pack: string, word: string) => {
      const files = Object.entries({ ".gitignore": "node_modules/\n", ...from.project(pack, word) });
      mkdirSync(join(laptop.spacePath, name), { recursive: true });
      for (const [path, text] of files) writeFileSync(join(laptop.spacePath, name, path), text);
      for (const [path, text] of files) await waitFor(`${name}/${path} on the server`, () => (existsSync(join(root, name, path)) && readFileSync(join(root, name, path), "utf8") === text ? true : undefined), { timeoutMs: SYNC_MS });
    };
    const file = (sessionId: string) => readFileSync(findTranscript(s.runner!.claudeConfigDir, sessionId)!, "utf8");
    /** How often the agent was told so, by its own file on the server. */
    const told = (sessionId: string, words: string) => file(sessionId).split("\n").filter((line) => line.includes('"role":"user"') && line.includes(words)).length;
    await t.ready();

    const [known, fresh] = await step("one message of a session that had a reply there, and the first one of a new session", "the gate (environment.md §10.1)", async () => {
      await put("known", "known-pack", "known-one");
      const sessionId = await trusted((await start("known", "fake:echo hello")).requestId);
      await event(sessionId, "the first reply's end", (e) => e.type === "turn.ended");
      await put("known", "known-more", "known-two");
      await put("fresh", "fresh-pack", "fresh-one");
      from.hold();
      await phone.prompt(sessionId, says("known-more"));
      await waiting(sessionId, "known-more");
      const other = await trusted((await start("fresh", "fake:sleep 120000")).requestId);
      await waiting(other, "fake:sleep");
      return [sessionId, other];
    });

    await step("Stop", "lease.revoke stop now (power.md §10.3), the end of the installs (environment.md §10.2)", async () => {
      const tapped = Date.now();
      const { power } = (await phone.stopServer(machineId)).body;
      expect(power).toMatchObject({ state: "stopping" });
      expect(power?.waitsFor, "no reply runs").toBeUndefined();
      const off = await t.power("the server is off", (p) => p.state === "off");
      expect(off.left).toBeUndefined();
      expect(Date.now() - tapped, "nobody waits for the packages").toBeLessThan(60_000);
      for (const id of [known, fresh]) await t.session(id, "it waits for the server", (x) => x.state === "paused" && x.pausedReason === "machine_offline");
      expect((await phone.session(known)).queueLength).toBe(1);
      expect(told(known, "known-more"), "its agent never had it").toBe(0);
    });

    await step("Start", "the queue, and handoff.md §11 for the first message", async () => {
      from.letGo();
      await phone.stepUp();
      await phone.startServer(machineId);
      for (const id of [known, fresh]) await t.session(id, "its reply came and ended", (x) => x.state === "idle" && x.queueLength === 0 && x.lastHolderDeviceId === machineId, READY_MS);
      // Without a file nobody can go on with a session: so its first message was in the agent's file, and that reply goes on.
      for (const id of [known, fresh]) {
        const reply = (await phone.allEvents(id)).findLast((e) => e.type === "turn.started" && typeof e.data.promptId === "string")!;
        expect((await ended(id, reply.data.turnId)).data.stopReason).toBe("end_turn");
      }
      expect([told(known, "known-more"), told(fresh, "fake:sleep")]).toEqual([1, 1]);
      await phone.prompt(fresh, says("fresh-pack"));
      for (const [id, word] of [[known, "known-two"], [fresh, "fresh-one"]] as const) {
        await waitFor(`the agent's shell says ${word}`, () => (file(id).includes(`node ${process.versions.node} says ${word}`) ? true : undefined), { timeoutMs: SYNC_MS });
      }
    });
  }, 600_000);

  it.runIf(sessionsOn)("goes on with another agent, which does the first message that waited for Claude", async () => {
    const { s, phone, laptop, machineId, root } = t.parts();
    const { trusted, waiting } = through(phone);
    await t.ready();
    const other = new OtherAgent(s);
    await other.add(machineId);
    mkdirSync(join(laptop.spacePath, "other"), { recursive: true });
    for (const [path, text] of Object.entries({ ".gitignore": "node_modules/\n", ...downloads!.project("other-pack", "other-one") })) writeFileSync(join(laptop.spacePath, "other", path), text);
    await waitFor("the project on the server", () => existsSync(join(root, "other", "package-lock.json")) || undefined, { timeoutMs: SYNC_MS });
    downloads!.hold();
    const first = await trusted((await phone.createSession(s.space.spaceId, `${other.work("first", 3, 100)}\nfake:echo first words`, "other", undefined, machineId)).requestId);
    await waiting(first, "fake:work");
    await phone.prompt(first, `${other.work("second", 3, 100)}\nfake:echo second words`);
    await phone.stepUp();
    expect((await phone.changeAgent(first, OTHER, { when: "now" })).status).toBe(202);

    // Until its first reply the old session is the one of the conversation; its message waits there too, and a new folder's card can come.
    const next = await waitFor("the other agent goes on", async (seen) => {
      const ss = (await phone.session(first)) as SessionSummary & { trust?: TrustCard };
      seen.value = ss;
      if (ss.agentChange?.state === "failed") throw new Error(`the change failed: ${JSON.stringify(ss.agentChange)}`);
      if (ss.agentChange?.state === "starting") downloads!.letGo();
      if (ss.pausedReason === "trust_needed" && ss.trust !== undefined) await phone.trustSession(first, ss.trust);
      return ss.continuedBy;
    }, { timeoutMs: READY_MS });
    await idle(s, next, machineId, READY_MS);
    // Claude's file has the first message as one of a stopped reply (D-966): what it began there is not done.
    expect(other.workedAlone().filter((r) => r.sid !== first).map((r) => `${r.label} ${r.what}`), "the work of each message, once").toEqual(["first done", "second done"]);
    const replies = (await phone.allEvents(next)).filter((e) => e.type === "turn.started" && typeof e.data.promptId === "string");
    expect(new Set(replies.map((e) => e.data.promptId)).size).toBe(2);
    expect(replies).toHaveLength(2);
  }, 600_000);
});
