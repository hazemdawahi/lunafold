// Stop and Start of a server of the owner's own (power.md §10 to §14, modes.md §8.1), from the phone and from a computer,
// with the real hub, the real daemon and the real runner. The server and its provider are stand-ins (provider-tools.ts).
// What runs there when it stops is a reply of a session of ours, or a command that somebody started from the computer.
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { OFF_MS, ownServer } from "../src/own-server.ts";
import { releaseBinaries, releaseSource } from "../src/binaries.ts";
import { requestJson } from "../src/http.ts";
import { ended, run, runs, starts, takesJobs } from "../src/job.ts";
import { harnessEnv } from "../src/paths.ts";
import { sessionsOn } from "../src/position.ts";
import type { OwnServerOptions } from "../src/provider-tools.ts";
import { eventsOf, findTranscript, step } from "../src/scenario.ts";
import { MACHINE_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);

if (gate.binaries === null) it.skip(`stop and start wait for: ${gate.missing.join("; ")}`, () => {});

const stackOf = (server: OwnServerOptions) => useStack(() => startStack({ env, binaries: gate.binaries, ownServer: server }));
/** What a reply left behind in the folder on the laptop. */
const text = (root: string, rel: string): string | null => (existsSync(join(root, rel)) ? readFileSync(join(root, rel), "utf8") : null);

describe.skipIf(gate.binaries === null)("stop and start of a server at AWS", () => {
  const t = ownServer(stackOf({ provider: "aws" }));
  let sid = "";
  /** The command that somebody started there. */
  let job = "";

  it("offers the start key once, and one tap makes a key that can start and stop this one server", async () => {
    const { phone, server, machineId } = t.parts();
    const p = await t.ready();
    expect(p).toMatchObject({ provider: "aws", by: ["computer"], key: "none", keyOffer: true });
    expect((await phone.machine()).alwaysOn).toBe(false);
    await phone.offerKey(machineId);
    await t.power("the key works", (x) => x.key === "ready" && x.by.includes("key"));
    const { user, policy, keys } = server.iam();
    expect([user, keys.length]).toEqual([`lunafold-${machineId}`, 1]);
    expect(JSON.parse(policy).Statement[0]).toMatchObject({ Effect: "Allow", Action: ["ec2:StartInstances", "ec2:StopInstances"], Resource: expect.stringContaining("instance/i-0123456789abcdef0") });
    expect(server.count("key start") + server.count("key stop"), "a check starts and stops nothing").toBe(0);
  });

  it.runIf(sessionsOn)("lets a running reply end, saves its last file, and only then switches the server off", async () => {
    const { phone, server, laptop, machineId } = t.parts();
    sid = await t.sessionThere("fake:echo hello from the server");
    const { prompt } = await phone.prompt(sid, "fake:write stop/first.txt the first file\nfake:sleep 6000\nfake:write stop/last.txt written in the last second\nfake:echo the reply ended");
    await t.turn(sid, prompt.promptId, "turn.started");
    const answer = await step("Stop", "hub: power/orders.ts", async () => (await phone.stopServer(machineId)).body);
    expect(answer.power).toMatchObject({ state: "stopping", step: "reply", waitsFor: [sid] });
    expect((await phone.session(sid)).state, "the reply goes on").toBe("running");
    const ended = await t.turn(sid, prompt.promptId, "turn.ended");
    expect(ended.data.stopReason).toBe("end_turn");
    expect(server.on, "the server while it saves").toBe(true);
    const off = await t.power("the server is off", (p) => p.state === "off");
    expect([off.left, server.count("tool stop"), server.count("key stop"), server.current]).toEqual([undefined, 1, 0, null]);
    expect(Math.min(...server.events.filter((e) => e.what === "tool stop").map((e) => e.at)), "asked only after the reply").toBeGreaterThan(Number(ended.ts));
    await waitFor("the last file is on the laptop", () => (text(laptop.spacePath, "stop/last.txt") === "written in the last second" ? true : undefined), { timeoutMs: 30_000 });
    await t.says(sid, (all) => all.includes("the reply ended"));
    expect(await phone.session(sid)).toMatchObject({ state: "idle", lastHolderDeviceId: machineId });
  });

  it.skipIf(sessionsOn)("names a running command first, gives it its time to save after the yes, and only then switches the server off", async () => {
    const { s, phone, server, laptop, machineId, root } = t.parts();
    mkdirSync(join(laptop.spacePath, "stop"));
    writeFileSync(join(laptop.spacePath, "stop", "README.md"), "# stop\n");
    await takesJobs(s, "stop/README.md");
    // It saves its last file at the end that it is asked for, as a training does, and that takes it a few seconds.
    job = (await starts(laptop, "stop", `trap 'sleep 4; printf "written in the last second" > last.txt; date +%s > ../stop/ended.txt; exit 0' TERM; printf "the first file" > first.txt; while :; do sleep 1; done`)).id;
    await waitFor("its first file", () => (text(root, "stop/first.txt") === null ? undefined : true), { timeoutMs: 30_000 });
    const refused = await step("Stop names what runs, and ends nothing", "power.md §11.5", async () =>
      waitFor("the hub knows that it runs", async (seen) => {
        const p = (await phone.machine()).power;
        seen.value = p;
        return (p?.programs?.length ?? 0) > 0 ? phone.stopServer(machineId, {}, [409]) : undefined;
      }, { timeoutMs: 90_000 }));
    expect((refused.body as unknown as { error: { code: string } }).error.code).toBe("machine_busy");
    expect([server.on, server.count("tool stop"), text(root, "stop/last.txt")]).toEqual([true, 0, null]);
    expect(await laptop.cliOk("jobs", "read", job), "it goes on").not.toMatch(/ended|stopped/);
    const answer = await step("Stop with the yes", "hub: power/orders.ts", async () => (await phone.stopServer(machineId, { endPrograms: true })).body);
    expect(answer.power?.state).toBe("stopping");
    const off = await t.power("the server is off", (p) => p.state === "off");
    expect([off.left, off.programs, server.count("tool stop"), server.count("key stop"), server.current]).toEqual([undefined, undefined, 1, 0, null]);
    await waitFor("the last file is on the laptop", () => (text(laptop.spacePath, "stop/last.txt") === "written in the last second" ? true : undefined), { timeoutMs: 30_000 });
    expect(Math.min(...server.events.filter((e) => e.what === "tool stop").map((e) => e.at)) / 1000, "asked only after the command had saved").toBeGreaterThanOrEqual(Number(text(root, "stop/ended.txt")));
    expect(await ended(laptop, job), "and the computer hears how it ended, from the hub").toContain("stopped");
  });

  it.skipIf(sessionsOn)("stays off, and a command for it starts nothing, now and later", async () => {
    const { s, phone, server, laptop } = t.parts();
    const { code, said } = await run(laptop, "stop", "echo no > waited.txt");
    expect(code, said).toBe(1);
    expect(said).toContain(`Nothing was started: ${MACHINE_NAME} is off. "lunafold start ${MACHINE_NAME}" turns it on.`);
    // With every computer off too, nobody asks the hub for anything, and the hub asks nobody.
    await laptop.stop();
    await sleep(3_000);
    const log = () => readFileSync(join(s.logsDir, "router.log"), "utf8").split("\n").filter((l) => /\b(GET|POST|PUT|DELETE)\b/.test(l)).length;
    const [requests, calls] = [log(), server.api.calls.length];
    await sleep(60_000);
    expect([log() - requests, server.api.calls.length - calls, server.count("on"), server.on]).toEqual([0, 0, 1, false]);
    expect((await phone.machine()).power).toMatchObject({ state: "off", by: ["key"], can: { start: true } });
  });

  it.runIf(sessionsOn)("stays off, and a message to its session waits and starts nothing", async () => {
    const { s, phone, server, laptop } = t.parts();
    await phone.prompt(sid, "fake:context\nfake:write stop/waited.txt it waited");
    await t.session(sid, "the message waits for the server", (x) => x.state === "paused" && x.pausedReason === "machine_offline" && x.queueLength === 1);
    // With every computer off too, nobody asks the hub for anything, and the hub asks nobody.
    await laptop.stop();
    await sleep(3_000);
    const log = () => readFileSync(join(s.logsDir, "router.log"), "utf8").split("\n").filter((l) => /\b(GET|POST|PUT|DELETE)\b/.test(l)).length;
    const [requests, calls] = [log(), server.api.calls.length];
    await sleep(60_000);
    expect([log() - requests, server.api.calls.length - calls, server.count("on"), server.on]).toEqual([0, 0, 1, false]);
    expect((await phone.machine()).power).toMatchObject({ state: "off", by: ["key"], can: { start: true } });
  });

  it("starts from the phone with every computer off, by the key, and what waited goes on by itself", async () => {
    const { phone, server, machineId, root, s } = t.parts();
    // It costs money: a page that nobody unlocked starts nothing.
    await phone.signIn();
    // Without a session of ours what waits for the server is a file, which the owner put into the folder with an app.
    if (!sessionsOn) expect((await s.dav.put("stop/waited.txt", "it waited")).status).toBe(201);
    expect((await phone.startServer(machineId, [403])).status).toBe(403);
    expect(server.count("key start")).toBe(0);
    await phone.stepUp();
    const taps = await Promise.all([phone.startServer(machineId), phone.startServer(machineId)]);
    expect(taps.map((x) => x.body.power?.state)).toEqual(["starting", "starting"]);
    await t.power("the server is on", (p) => p.state === "on");
    if (sessionsOn) await t.session(sid, "the message that waited ran there", (x) => x.state === "idle" && x.queueLength === 0 && x.lastHolderDeviceId === machineId);
    else await waitFor("the file that waited is there", () => (text(root, "stop/waited.txt") === null ? undefined : true), { timeoutMs: 90_000 });
    expect([server.count("key start"), server.count("tool start"), server.count("on")]).toEqual([1, 0, 2]);
    expect(text(root, "stop/waited.txt")).toBe("it waited");
    if (!sessionsOn) return;
    // The agent went on with its conversation: it read back what was said before the stop.
    await t.says(sid, (all) => all.slice(all.lastIndexOf("context {")).includes("fake:write stop/last.txt written in the last second"));
    expect(findTranscript(s.runner!.claudeConfigDir, sid)).not.toBeNull();
  });

  it("gives back the laptop all that happened while it was off", async () => {
    const { laptop } = t.parts();
    await laptop.start();
    expect((await t.allFilesTheSame()).has("stop/waited.txt")).toBe(true);
    await t.power("the laptop counts again", (p) => p.by.includes("computer"));
  });

  it.skipIf(sessionsOn)("Keep it on: Start while a command still saves takes the stop back, and the server goes on", async () => {
    const { s, phone, server, laptop, machineId, root } = t.parts();
    await takesJobs(s, "stop");
    const [before, stops] = [server.count("on"), server.count("tool stop")];
    job = (await starts(laptop, "stop", `trap 'touch asked; sleep 6; printf "kept on" > kept.txt; exit 0' TERM; while :; do sleep 1; done`)).id;
    expect((await phone.stopServer(machineId, { endPrograms: true })).body.power?.state).toBe("stopping");
    await waitFor("the command was asked to end", () => (existsSync(join(root, "stop/asked")) ? true : undefined), { timeoutMs: 30_000 });
    expect((await phone.startServer(machineId)).body.power?.state).toBe("on");
    await waitFor("it had its time to save all the same", () => (text(laptop.spacePath, "stop/kept.txt") === "kept on" ? true : undefined), { timeoutMs: 60_000 });
    // Work goes on after it, too.
    expect(await runs(laptop, "stop", "echo still here")).toContain("still here");
    expect([server.on, server.count("on"), server.count("tool stop")]).toEqual([true, before, stops]);
  });

  it.runIf(sessionsOn)("Keep it on: Start while the reply still runs takes the stop back, and the reply never notices", async () => {
    const { phone, server, machineId } = t.parts();
    const before = server.count("on");
    const { prompt } = await phone.prompt(sid, "fake:sleep 5000\nfake:write stop/kept.txt kept on");
    await t.turn(sid, prompt.promptId, "turn.started");
    expect((await phone.stopServer(machineId)).body.power?.step).toBe("reply");
    expect((await phone.startServer(machineId)).body.power?.state).toBe("on");
    expect((await t.turn(sid, prompt.promptId, "turn.ended")).data.stopReason).toBe("end_turn");
    // Work goes on after it, too.
    const next = await phone.prompt(sid, "fake:echo still here");
    await t.turn(sid, next.prompt.promptId, "turn.ended");
    expect([server.on, server.count("on"), server.count("tool stop")]).toEqual([true, before, 1]);
  });

  it.skipIf(sessionsOn)("Stop now: a command that does not listen is ended, all it wrote is saved, and none begins again after the next start", async () => {
    const { s, phone, server, laptop, machineId, root } = t.parts();
    await takesJobs(s, "stop");
    job = (await starts(laptop, "stop", `trap "" TERM; echo began >> begins.txt; printf "before the cut" > cut.txt; sleep 90; printf "after the cut" > after.txt`)).id;
    await waitFor("its first file", () => (text(root, "stop/cut.txt") === null ? undefined : true), { timeoutMs: 30_000 });
    const tapped = Date.now();
    await phone.stopServer(machineId, { now: true, endPrograms: true });
    await t.power("the server is off", (p) => p.state === "off");
    expect(Date.now() - tapped, "well before the command would have ended").toBeLessThan(80_000);
    await waitFor("its file is on the laptop", () => (text(laptop.spacePath, "stop/cut.txt") === "before the cut" ? true : undefined), { timeoutMs: 30_000 });
    const before = server.count("on");
    await phone.stepUp();
    await phone.startServer(machineId);
    await t.power("the server is on", (p) => p.state === "on");
    await takesJobs(s, "stop");
    expect(await runs(laptop, "stop", "echo sent after the start")).toContain("sent after the start");
    expect([text(root, "stop/begins.txt"), text(root, "stop/after.txt")]).toEqual(["began\n", null]);
    expect(server.count("on")).toBe(before + 1);
    await t.allFilesTheSame();
  });

  it.runIf(sessionsOn)("Stop now: the reply is cut, all it wrote is saved, and it goes on after the next start (Start and send)", async () => {
    const { phone, server, laptop, machineId, root } = t.parts();
    const { prompt } = await phone.prompt(sid, "fake:write stop/cut.txt before the cut\nfake:sleep 90000\nfake:write stop/after.txt after the cut");
    await t.turn(sid, prompt.promptId, "turn.started");
    await waitFor("its first file", () => (text(root, "stop/cut.txt") === null ? undefined : true), { timeoutMs: 30_000 });
    const tapped = Date.now();
    await phone.stopServer(machineId);
    await phone.stopServer(machineId, { now: true });
    await t.power("the server is off", (p) => p.state === "off");
    expect(Date.now() - tapped, "well before the reply would have ended").toBeLessThan(80_000);
    await waitFor("its file is on the laptop", () => (text(laptop.spacePath, "stop/cut.txt") === "before the cut" ? true : undefined), { timeoutMs: 30_000 });
    await t.session(sid, "it waits for the server", (x) => x.state === "paused" && x.pausedReason === "machine_offline");
    // "Start and send" is a start and then the prompt (modes.md §8.1).
    const starts = server.count("on");
    await phone.stepUp();
    await phone.startServer(machineId);
    const sent = await phone.prompt(sid, "fake:echo sent with the start");
    await t.turn(sid, sent.prompt.promptId, "turn.ended", 240_000);
    const events = await phone.allEvents(sid);
    expect(eventsOf(events, "turn.started").filter((e) => e.data.promptId === sent.prompt.promptId)).toHaveLength(1);
    expect(server.count("on")).toBe(starts + 1);
    await t.allFilesTheSame();
  });

  it.runIf(sessionsOn)("a session that the owner starts on a server that is off is his Start, with the unlock and never without", async () => {
    const { s, phone, server, machineId } = t.parts();
    await phone.stopServer(machineId, { now: true });
    await t.power("the server is off", (p) => p.state === "off");
    const starts = server.count("on");
    await phone.signIn();
    await expect(phone.createSession(s.space.spaceId, "fake:echo no", "", undefined, machineId)).rejects.toMatchObject({ status: 403, code: "step_up_required" });
    expect([server.count("on"), (await phone.machine()).power?.state]).toEqual([starts, "off"]);
    await phone.stepUp();
    const id = await t.sessionThere("fake:echo a new session on a server that was off");
    expect(server.count("on")).toBe(starts + 1);
    await t.says(id, (all) => all.includes("a new session on a server that was off"));
    expect(s.server!.count("tool start") + s.server!.count("key start")).toBe(server.count("on") - 1);
  });
});

describe.skipIf(gate.binaries === null)("a server of two computers, removed and added again", () => {
  const t = ownServer(stackOf({ provider: "aws" }));

  it("two computers do one stop and one start between them, also when one is away", async () => {
    const { s, phone, server, laptop, machineId } = t.parts();
    await t.ready();
    const second = await s.addLaptop("e2e-desktop");
    await second.waitConnected();
    await sleep(3_000); // it looks for the server as soon as the hub names it
    await phone.stopServer(machineId);
    await t.power("the server is off", (p) => p.state === "off");
    expect(server.count("tool stop")).toBe(1);
    await laptop.stop();
    await t.power("the other computer can start it", (p) => p.can.start && p.by.includes("computer"));
    await phone.startServer(machineId);
    await t.power("the server is on", (p) => p.state === "on");
    expect([server.count("tool start"), server.count("key start"), server.count("on")]).toEqual([1, 0, 2]);
    await laptop.start();
  });

  it("removed, it stays on, its key and its tag go, and nothing can stop it any more; added again it is a new server", async () => {
    const { s, phone, server, machineId } = t.parts();
    await phone.offerKey(machineId);
    await t.power("the key works", (p) => p.key === "ready");
    expect(server.iam().keys).toHaveLength(1);
    await phone.stepUp();
    await phone.web("DELETE", `/v1/devices/${machineId}`);
    await waitFor("its key and its tag are gone", (seen) => {
      seen.value = { keys: server.iam().keys.map((k) => k.id), tag: server.tag() };
      return server.iam().keys.length === 0 && server.tag() === "" ? true : undefined;
    }, { timeoutMs: 90_000 });
    const refused = await phone.stopServer(machineId, {}, [404, 409]);
    expect(refused.status).toBeGreaterThanOrEqual(404);
    const calls = [server.count("tool stop"), server.count("key stop")];
    expect(server.on, "a removal stops nothing").toBe(true);

    const { code } = await phone.createEnrollmentCode(s.boot.admin.token, MACHINE_NAME);
    const added = await requestJson<{ device: { deviceId: string }; token: string }>(`${s.router.url}/v1/enroll`, { body: { code, appVersion: "0.0.0", os: "linux", arch: "arm64" } });
    expect(added.body.device.deviceId).not.toBe(machineId);
    await phone.bearer(s.boot.admin.token, "POST", `/v1/devices/${added.body.device.deviceId}/whole-folder`); // the yes to the whole folder
    await server.addAgain(added.body.token);
    await waitFor("the new server is connected", async (seen) => {
      const m = await phone.machine();
      seen.value = m;
      return m.deviceId === added.body.device.deviceId && m.state === "ready" ? true : undefined;
    }, { timeoutMs: 60_000 });
    // Its tag is gone, so whose it is has to be said on a computer once more: until then it is always on.
    const m = await phone.machine();
    expect([m.alwaysOn, m.power?.can.stop ?? false]).toEqual([true, false]);
    expect([server.count("tool stop"), server.count("key stop"), server.on]).toEqual([...calls, true]);
  });
});

/** The release before Stop and Start: beside any part of it the server is always on, and all else works. */
const OLDER = "v0.1.3";
const old = gate.binaries === null ? null : await releaseBinaries(env, OLDER);
const oldHub = gate.binaries === null ? null : await releaseSource(env, OLDER);
if (sessionsOn && gate.binaries !== null && (old === null || oldHub === null)) it.skip(`Stop and Start beside ${OLDER} waits for: the tag ${OLDER} in this clone`, () => {});

describe.runIf(sessionsOn).each([
  { part: "computer", more: { laptopBinaries: old } },
  { part: "server", more: { runnerBinaries: old } },
  { part: "hub", more: { hubSource: oldHub } },
].filter((x) => Object.values(x.more)[0] != null))(`the $part is that of ${OLDER}`, ({ part, more }) => {
  const t = ownServer(useStack(() => startStack({ env, binaries: gate.binaries, ownServer: { provider: "aws" }, ...more })));

  it("the server is always on, nothing offers a stop, and a session runs there", async () => {
    const { s, phone, server, laptop, machineId } = t.parts();
    await waitFor("the server is connected", async (seen) => {
      const m = await phone.machine();
      seen.value = m;
      return m.state === "ready" ? true : undefined;
    }, { timeoutMs: 60_000 });
    await sleep(3_000); // a server of that release connects twice at its very first start, and loses a session in between
    const { requestId } = await phone.createSession(s.space.spaceId, "fake:write old/there.txt there", "", undefined, part === "hub" ? undefined : machineId);
    await waitFor("the session ran", async (seen) => {
      const r = await phone.sessionRequest(requestId);
      seen.value = r;
      return r.sessionId !== null && (await phone.session(r.sessionId)).state === "idle" ? true : undefined;
    }, { timeoutMs: 90_000 });
    await t.allFilesTheSame();
    // Long enough for every report of a power and every look for the owner's server.
    await sleep(5_000);
    const m = await phone.machine();
    expect([m.alwaysOn, m.power?.can.stop ?? false, m.power?.can.start ?? false]).toEqual([true, false, false]);
    expect((await phone.stopServer(machineId, {}, [404, 405, 409, 501])).status).toBeGreaterThanOrEqual(404);
    expect([server.on, server.count("tool stop"), server.count("key stop"), server.count("on")]).toEqual([true, 0, 0, 1]);
    expect(text(laptop.spacePath, "old/there.txt")).toBe("there");
  });
});

describe.skipIf(gate.binaries === null)("stop and start of a server that switches itself off", () => {
  const t = ownServer(stackOf({ provider: "hetzner" }));

  it("`lunafold stop` and `lunafold start`: its own helper switches it off, and the computer starts it", async () => {
    const { s, phone, server, laptop } = t.parts();
    const p = await t.ready();
    expect(p).toMatchObject({ provider: "hetzner", key: "none", by: ["helper", "computer"] });
    expect(p.keyOffer ?? false, "there is no key that can start one server only").toBe(false);
    let sid = "";
    if (sessionsOn) sid = await t.sessionThere("fake:write helper/one.txt one");
    else {
      mkdirSync(join(laptop.spacePath, "helper"));
      writeFileSync(join(laptop.spacePath, "helper", "README.md"), "# helper\n");
      await takesJobs(s, "helper/README.md");
      await runs(laptop, "helper", "printf one > one.txt");
    }
    const stopped = await laptop.cliOk("stop", MACHINE_NAME);
    expect(stopped).toContain(MACHINE_NAME);
    await t.power("the server is off", (x) => x.state === "off");
    await server.waitOff();
    expect([server.count("helper off"), server.count("tool stop")]).toEqual([1, 0]);
    expect(text(laptop.spacePath, "helper/one.txt")).toBe("one");
    await laptop.cliOk("start", MACHINE_NAME);
    await t.power("the server is on", (x) => x.state === "on");
    expect([server.count("tool start"), server.count("on")]).toEqual([1, 2]);
    if (sessionsOn) {
      const { prompt } = await phone.prompt(sid, "fake:write helper/two.txt two");
      await t.turn(sid, prompt.promptId, "turn.ended");
    } else {
      await takesJobs(s, "helper");
      await runs(laptop, "helper", "printf two > two.txt");
    }
    expect((await t.allFilesTheSame()).has("helper/two.txt")).toBe(true);
  });

  it("no helper answers: the computer's tool does it, after the same save", async () => {
    const { phone, server, machineId } = t.parts();
    server.helper = false;
    const [helped, toolStops] = [server.count("helper off"), server.count("tool stop")];
    await phone.stopServer(machineId);
    await t.power("the server is off", (x) => x.state === "off");
    expect([server.count("helper off"), server.count("tool stop")]).toEqual([helped, toolStops + 1]);
  });

  it("with every computer off, a server without a key says that a computer has to be awake", async () => {
    const { phone, server, laptop, machineId } = t.parts();
    await laptop.stop();
    await phone.stepUp();
    await t.power("nobody can start it now", (x) => x.state === "off" && x.asleep === true && !x.can.start, 60_000);
    const refused = await phone.startServer(machineId, [409]);
    expect([refused.status, (refused.body as unknown as { error: { details: { state: string } } }).error.details.state]).toEqual([409, "no_way"]);
    expect(server.on).toBe(false);
    await laptop.start();
    await t.power("the computer is back", (x) => x.can.start);
    await phone.startServer(machineId);
    await t.power("the server is on", (x) => x.state === "on");
  });
});

describe.skipIf(gate.binaries === null)("a server with disks that a stop erases", () => {
  const t = ownServer(stackOf({ provider: "aws", localDisks: true }));

  it("asks first, and does nothing without the yes", async () => {
    const { phone, server, machineId } = t.parts();
    const p = await t.ready();
    expect(p.erases).toBe("yes");
    const refused = await phone.stopServer(machineId, {}, [409]);
    expect([refused.status, (refused.body as unknown as { error: { code: string } }).error.code]).toEqual([409, "would_erase"]);
    await sleep(DEFAULTS.powerProgressMinMs);
    expect([(await phone.machine()).power?.state, server.on, server.count("tool stop")]).toEqual(["on", true, 0]);
    await phone.stopServer(machineId, { eraseOK: true });
    await t.power("the server is off", (x) => x.state === "off");
    expect(server.count("tool stop")).toBe(1);
  });
});
