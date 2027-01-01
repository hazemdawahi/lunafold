// The storm for what people get: Lunafold runs no sessions of its own. Two computers and a server do what a day brings, all
// at once, while kills, sleeps and broken lines fall on each of them and on the hub.
//
// The work: four conversations, three of Claude Code and one of Codex, that somebody carries from computer to computer
// (lib/talk.ts); a person on each computer who edits own files and shared ones, renames folders and deletes; another
// computer that saves files; a program that writes all the time; git commits in one project from both sides; and in that project two
// commands at once, one on the server and one on the other computer (lib/jobs.ts).
//
// At the end, with everything healed: both computers and the hub have the same files, and the server has those of the one
// project in which commands ran there; each text that somebody
// wrote is at its path, in a copy or in the history; every word that was said is in the sessions once, or once in a second
// session; one more message on each computer goes through; each command ran once and its result came home; nothing of a
// conversation is on the server, and nothing is left that a person would have to answer.
//
// The hub is the one that most people have: the Free plan, with its files in the hub itself. The seed, the rounds and their
// length come from the variables of storm.test.ts.
import { execFile } from "node:child_process";
import { chmodSync, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { promisify } from "node:util";
import { afterAll, it } from "vitest";
import { busyProgram } from "../chaos/lib/busy-program.ts";
import { groupsOf, processTree, signalGroups } from "../chaos/lib/power-faults.ts";
import { startProxy, type FaultProxy } from "../chaos/lib/proxy.ts";
import { wordsOnce } from "../chaos/lib/typed-world.ts";
import { Elsewhere } from "../src/elsewhere.ts";
import { holding } from "../src/holding.ts";
import { harnessEnv } from "../src/paths.ts";
import type { SessionSummary } from "../src/phone.ts";
import { CONFLICT_COPY, localTree } from "../src/scenario.ts"; // PROOF: localTree
import { serverHolds } from "../src/server-holds.ts";
import { MACHINE_NAME, startStack } from "../src/stack.ts";
import { codexHome, hubConversations, type Kind } from "../src/typed.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { equalSides, idOf, Kept, Written } from "./lib/files.ts";
import { Jobs, type Start, type Target } from "./lib/jobs.ts";
import { Seat } from "./lib/seat.ts";
import { again, between, COMPUTER, EQUAL_MS, faultsOf, Finds, frozen, holds, HUB, network, NETWORK, pick, planOf, REST_MS, ROUND_S, ROUNDS, seedOr, SERVER, streams, strikeAll, type Fault, type Lane } from "./lib/storm.ts";
import { AFTER, cameOf, soFar, Talk } from "./lib/talk.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SEED = seedOr(3);
const stream = streams(SEED);
const DESKTOP = "e2e-desktop";
const PROJECT = "proj";
/** The last fault begins before the round is over, holds for at most 70 s, and what it hit starts anew after it. */
const PART_MS = 180_000;
const KINDS: Kind[] = ["claude", "claude", "claude", "codex"];
/** A crash is only the program that works on the server: its commands live on. A kill is the whole server. */
const LANES: Record<string, Lane> = {
  laptop: COMPUTER,
  desktop: COMPUTER,
  server: { gap: SERVER.gap, kinds: { ...SERVER.kinds, crash: [0.2, 15] } },
  hub: HUB,
  "laptop's network": NETWORK,
  "desktop's network": NETWORK,
  "server's network": NETWORK,
};

/** A round goes on until it did its work, for at most so many times its length: a slow machine gets as far as a fast one. */
const MOST = 5;
/** Faults go on as well, drawn from the same seed, with so many times the calm between two: else both computers are hardly ever at the hub at once. */
const RARER = 4;
/** A round has at least this, or it was no storm. */
const LEAST = {
  "prompts on the computer with fewer": 5,
  "changes of the computer": 1,
  "second sessions": 1,
  "replies without the line or the daemon": 1,
  files: 100,
  "shared files with two writers": 3,
  jobs: 2, // one on the server and one on a computer, in the calm after the storm at the latest
  "sides with a command that ran when a fault fell on it": 2, // the server and a computer
};

let lines: FaultProxy[] = [];
afterAll(async () => {
  for (const l of lines) await l.close();
});

if (gate.binaries === null) {
  it.skip(`the storm waits for: ${gate.missing.join("; ")}`, () => {});
}

const stack = gate.binaries === null ? null : useStack(async () => {
  lines = await Promise.all([30, 31, 32].map((n) => startProxy({ port: env.portBase + n, targetPort: env.portBase })));
  return startStack({
    env, binaries: gate.binaries, laptopFolder: "dev", laptopRoom: true, laptopRouterUrl: lines[0]!.httpsUrl(), runnerRouterUrl: lines[1]!.httpsUrl(),
    routerVars: { LUNAFOLD_PLAN: "free", LUNAFOLD_STORAGE: "do" },
  });
});

it.skipIf(stack === null)(`the storm of typed conversations, seed ${SEED}`, { timeout: 240_000 + ROUNDS * (MOST * ROUND_S * 1000 + PART_MS + REST_MS + 3 * EQUAL_MS + 120_000) }, async () => {
  const s = stack!();
  const { phone, spaceNs: ns } = s;
  const provider = s.provider!;
  const finds = new Finds();
  const { find, noted, attempt } = { find: finds.find.bind(finds), noted: finds.noted.bind(finds), attempt: finds.attempt.bind(finds) };
  const say = (text: string) => console.info(`[storm] ${text}`);

  // ---- The start: a git project on every side, and Codex on both computers ----
  const a = s.laptop!;
  await a.stop();
  const codex = join(s.stubs!.binDir, "codex");
  writeFileSync(codex, `#!/bin/sh\n[ "$*" = --version ] && echo "codex-cli 0.180.0" && exit 0\nexit 3\n`);
  chmodSync(codex, 0o755);
  mkdirSync(codexHome(a), { recursive: true, mode: 0o700 });
  // On a busy disk one commit was seen to take 50 s: nothing else may stand still for it, and nobody cuts it, which leaves a lock behind.
  const git = async (root: string, ...args: string[]): Promise<string> =>
    (await promisify(execFile)("git", args, {
      cwd: join(root, PROJECT),
      env: { PATH: process.env.PATH!, HOME: "/var/empty", GIT_CONFIG_GLOBAL: "/dev/null", GIT_CONFIG_SYSTEM: "/dev/null", GIT_OPTIONAL_LOCKS: "0", GIT_AUTHOR_NAME: "e2e", GIT_AUTHOR_EMAIL: "t@example.com", GIT_COMMITTER_NAME: "e2e", GIT_COMMITTER_EMAIL: "t@example.com" },
    })).stdout.trim();
  mkdirSync(join(a.spacePath, PROJECT));
  Jobs.script(join(a.spacePath, PROJECT));
  await git(a.spacePath, "init", "-q", "-b", "main");
  await git(a.spacePath, "add", "-A");
  await git(a.spacePath, "commit", "-q", "-m", "one");
  await a.start();
  const b = await s.addLaptop(DESKTOP, { folder: "work/code", routerUrl: lines[2]!.httpsUrl() });
  await b.stop();
  mkdirSync(codexHome(b), { recursive: true, mode: 0o700 });
  await b.start();
  await serverHolds(s, `${PROJECT}/job.sh`);
  const third = await Elsewhere.add(s, "Study");
  await waitFor("the project is on the desktop", () => (existsSync(join(b.spacePath, PROJECT, ".git/index")) ? true : undefined), { timeoutMs: 60_000 });
  const machineRoot = s.runner!.spaceRoot(s.space.davName);
  const server: Target = { name: "server", machine: MACHINE_NAME, deviceId: s.machine.device.deviceId, restarts: [] };
  const jobs = new Jobs(phone, PROJECT, join(s.runDir, "starts.log"));
  /** Every commit that somebody made. */
  const commits: string[] = [];

  for (let round = 1; round <= ROUNDS; round++) {
    const faults = faultsOf(stream, LANES, round, 1);
    say(`seed ${SEED}, round ${round} of ${ROUNDS}: ${planOf(faults)}`);
    for (const l of [a, b]) for (const k of KINDS.keys()) mkdirSync(join(l.spacePath, `talk-r${round}-${k}`), { recursive: true });
    finds.begin(round);
    const { t0 } = finds;
    let over = false;
    let lasted = 0;
    const on = () => !over;
    const chance = (what: string) => stream(`round ${round} ${what}`);
    const program = busyProgram(join(a.spacePath, `busy/r${round}`));
    const laptop = new Seat("laptop", a, lines[0]!, program);
    const desktop = new Seat("desktop", b, lines[2]!, null);
    const seats = [laptop, desktop] as const;
    const pc = (seat: Seat): Target => ({ name: seat.name, machine: seat.laptop.o.deviceName, deviceId: seat.laptop.o.boot.laptop.device.deviceId, restarts: [] });

    // ---- Work ----
    const written = new Written(finds, on);
    const talks = KINDS.map((kind, k) => new Talk(`r${round} talk ${k}`, kind, `talk-r${round}-${k}`, seats, chance(`talk ${k}`), finds));
    const people = seats.map((seat) => (what: string) => ({ name: seat.name, space: seat.laptop.spacePath, dirs: [`own-${seat.name}`, `notes/${seat.name}`], r: chance(`${seat.name} ${what}`), awake: () => seat.awake }));
    let committed = 0;
    const commitsAt = async (seat: Seat) => {
      const r = chance(`${seat.name} git`);
      const root = seat.laptop.spacePath;
      while (on()) {
        await sleep(between(r, 2_000, 7_000));
        if (!seat.awake) continue;
        const path = `git-${seat.name}/r${round}-c${committed++}.txt`;
        const text = `${path}\n`;
        mkdirSync(join(root, PROJECT, `git-${seat.name}`), { recursive: true });
        writeFileSync(join(root, PROJECT, path), text);
        written.own.set(`${PROJECT}/${path}`, text);
        try {
          await git(root, "add", path);
          await git(root, "commit", "-q", "-m", path, "--", path);
          commits.push(await git(root, "rev-parse", "HEAD"));
        } catch (e) {
          noted("git said no", `${path}: ${String((e as { stderr?: string }).stderr ?? e).trim().slice(0, 120)}`);
        }
      }
    };
    let asked = 0;
    const ask = (from: Seat, target: Target, seconds: number): Promise<Start> => jobs.run(from, target, `r${round}-j${asked++}-${target.name}`, seconds);
    /** Two commands at once, again and again until both have started; then the next two. */
    const works = async () => {
      const r = chance("jobs");
      await sleep(between(r, 500, 8_000));
      while (on()) {
        const from = pick(r, seats);
        const seconds = Math.floor(between(r, 3, 12));
        await Promise.all([server, pc(seats.find((x) => x !== from)!)].map(async (target) => {
          while (on() && Jobs.refused(await ask(from, target, seconds))) await sleep(1_000);
        }));
        await sleep(between(r, 500, 2_000));
      }
    };

    // ---- Faults ----
    const strikes: Record<string, (f: Fault) => Promise<void | false>> = {
      server: async (f) => {
        const p = provider.current;
        if (p === null || !p.running) return false;
        if (f.what === "freeze") return frozen(f, p.pid!);
        if (f.what === "crash") {
          const works = processTree(p.pid!).find((x) => x.command.endsWith("runner work"));
          if (works === undefined) return false;
          process.kill(works.pid, "SIGKILL");
        } else {
          signalGroups(groupsOf(p.pid!), "SIGKILL");
          server.restarts.push(Date.now());
        }
        await holds(f);
        // Its owner starts it, again and again while the hub is away or still calls it ready.
        for (const end = Date.now() + 40_000; provider.current?.running !== true && Date.now() < end; await sleep(2_000)) {
          await attempt("the server's start", () => phone.machineAction("start", {}, [200, 202, 409]));
        }
      },
      hub: async (f) => {
        await s.router.kill();
        await holds(f);
        await attempt("the hub's start", () => s.router.start());
      },
      "server's network": (f) => network(f, lines[1]!, chance(`${f.lane} ${f.at}`)),
    };
    const fell = new Map<string, number>();
    /** Where a command ran when a fault fell on its machine, on that machine's line or on the hub. */
    const under = new Set<"the server" | "a computer">();
    const runsAt = (lane: string): Start[] => jobs.starts.filter((x) => (lane === "hub" || lane.startsWith(x.on.name)) && jobs.runs(x));
    /** One fell on this lane's side already; the hub's lane has both. */
    const fellOn = (lane: string): boolean => (lane === "hub" ? under.size === 2 : under.has(lane.startsWith(server.name) ? "the server" : "a computer"));
    const strike = async (f: Fault): Promise<void> => {
      const which = f.lane;
      const seat = seats.find((x) => which.startsWith(x.name));
      const running = runsAt(which);
      const hit = await (seat === undefined ? strikes[which]!(f) : seat.strike(f, chance(`${f.lane} ${f.at}`), finds));
      if (hit === false) noted("a fault that found nobody", `${f.lane} ${f.what}`);
      else {
        fell.set(f.what, (fell.get(f.what) ?? 0) + 1);
        for (const x of running) under.add(x.on === server ? "the server" : "a computer");
      }
    };
    const lane = async (which: string): Promise<void> => {
      await strikeAll(t0, faults.filter((x) => x.lane === which), strike);
      const { gap: [from, to], kinds } = LANES[which]!;
      const r = stream(`round ${round} ${which}, later`);
      while (on()) {
        for (const end = Date.now() + between(r, from, to) * RARER * 1000; on() && Date.now() < end; ) await sleep(100);
        // Most starts find the other machine away, so few commands run. While none was hit on this side, a later fault waits for the next one.
        for (const end = Date.now() + 30_000; on() && !fellOn(which) && runsAt(which).length === 0 && Date.now() < end; ) await sleep(100);
        if (!on()) return;
        const what = pick(r, Object.keys(kinds));
        const f: Fault = { at: (Date.now() - t0) / 1000, lane: which, what, hold: between(r, ...kinds[what]!), session: 0 };
        noted("faults after the usual length", planOf([f]));
        await strike(f);
      }
    };

    // ---- Was it a storm? Asked while it goes on, and at the end once more ----
    const by = (seat: Seat) => talks.flatMap((t) => [...t.words]).filter(([w, x]) => x === seat && !w.startsWith("heard ") && !w.endsWith(AFTER)).length;
    const work = (counts: { moves: number; second: number; jobs: number }) => {
      const writers = new Map<string, Set<string>>();
      for (const key of written.shared.keys()) {
        const [who = "", path = ""] = key.split(" ");
        writers.set(path, (writers.get(path) ?? new Set()).add(who));
      }
      return {
        "prompts on the computer with fewer": Math.min(by(laptop), by(desktop)),
        "prompts on the other one": Math.max(by(laptop), by(desktop)),
        "changes of the computer": counts.moves,
        "second sessions": counts.second,
        "replies without the line or the daemon": talks.flatMap((t) => t.replies).filter((x) => x.seat.without.some((y) => x.from < y.to && y.from < x.to)).length,
        ...Object.fromEntries(fell),
        files: written.own.size,
        "shared files with two writers": [...writers.values()].filter((x) => x.size > 1).length,
        jobs: counts.jobs,
        "sides with a command that ran when a fault fell on it": under.size,
      };
    };
    const lacks = (had: ReturnType<typeof work>): string[] => [
      ...Object.entries(LEAST).flatMap(([what, least]) => (had[what as keyof typeof LEAST] < least ? [`${had[what as keyof typeof LEAST]} ${what}, and at least ${least} are asked for`] : [])),
      ...[...new Set(faults.map((f) => f.what))].flatMap((what) => (fell.has(what) ? [] : [`no fault of the kind "${what}" hit anything`])),
    ];
    const lacking = (): boolean => {
      const all = talks.map(soFar);
      return lacks(work({ moves: all.reduce((n, x) => n + x.moves, 0), second: all.reduce((n, x) => n + x.second, 0), jobs: LEAST.jobs })).length > 0;
    };
    const clock = async (): Promise<void> => {
      await sleep(ROUND_S * 1000);
      while (lacking() && Date.now() < t0 + MOST * ROUND_S * 1000) await sleep(500);
      lasted = Math.round((Date.now() - t0) / 1000);
      over = true;
    };
    const working = works();
    const parts: [string, Promise<unknown>][] = [
      ...seats.flatMap((seat, i): [string, Promise<unknown>][] => [
        [`the person on the ${seat.name}`, written.person(people[i]!("person"))],
        [`the folders on the ${seat.name}`, written.folders(people[i]!("folders"))],
        [`the commits on the ${seat.name}`, commitsAt(seat)],
      ]),
      ...talks.map((t): [string, Promise<unknown>] => [t.name, t.run(on)]),
      ["the round's end", clock()],
      ["another computer", written.elsewhere(third, chance("phone"))],
      ...Object.keys(LANES).map((x): [string, Promise<unknown>] => [`the faults of the ${x}`, lane(x)]),
    ];
    await Promise.all(parts.map(([what, part]) => finds.ends(what, part, MOST * ROUND_S * 1000 + PART_MS)));

    // ---- Everything is well again: all come to rest ----
    program.kill("SIGKILL");
    for (const l of lines) l.heal();
    const healed = Date.now();
    const since = () => `${((Date.now() - healed) / 1000).toFixed(0)} s after everything was well again`;
    let seen: unknown = null;
    /** Waits until `is` holds, at most until REST_MS after the storm. */
    const rests = async (is: () => Promise<boolean>): Promise<boolean> => {
      for (;;) {
        if (await is().catch((e: unknown) => ((seen = String(e).slice(0, 300)), false))) return true;
        if (Date.now() > healed + REST_MS) return false;
        await sleep(1_000);
      }
    };
    const up = await rests(async () => {
      if (!s.router.process.running) await s.router.start();
      for (const { laptop: l } of seats) if (l.daemon?.running !== true) await l.start();
      if (provider.current?.running !== true) await phone.machineAction("start", {}, [200, 202, 409]);
      const [here, there, machine] = [await a.control.status(), await b.control.status(), await phone.machine()];
      seen = [here.router, there.router, machine.state, provider.current?.running]; // the hub calls a server ready until it was silent for a while
      return here.router.connected && there.router.connected && machine.state === "ready" && provider.current?.running === true;
    });
    if (!up) find(`not everybody is back ${since()}: ${JSON.stringify(seen)}`);
    for (const t of talks) await t.ends();

    // ---- The commands: at least one ran to its end on the server and one on another computer ----
    const mine = () => jobs.starts.filter((x) => x.at >= t0);
    const settled = async (): Promise<boolean> => {
      const views = await jobs.views();
      const open = mine().filter((x) => {
        const view = views.find((v) => v.jobId === Jobs.idOf(x));
        return view === undefined ? x.code === null : view.endedAt === null && view.notStarted === undefined ? true : view.endSeq === undefined && jobs.began(x) > 0 && view.lost !== true;
      });
      seen = open.map((x) => [x.tag, x.said.slice(-160), views.find((v) => v.jobId === Jobs.idOf(x)) ?? null]);
      return open.length === 0;
    };
    if (!(await rests(settled))) find(`not every command is over ${since()}: ${JSON.stringify(seen).slice(0, 900)}`);
    jobs.leave();
    await finds.ends("the person who runs commands", working, MOST * ROUND_S * 1000 + PART_MS + REST_MS);
    for (const target of [server, pc(desktop)]) {
      const there = (x: Start) => (target === server ? x.on === server : x.on !== server);
      const views = await jobs.views();
      if (mine().some((x) => there(x) && jobs.began(x) > 0 && views.some((v) => v.jobId === Jobs.idOf(x) && v.endSeq !== undefined))) continue;
      noted("a command that had to wait for the end of the storm", target.name);
      await rests(async () => !Jobs.refused(await ask(laptop, target, 5)));
      if (!(await rests(settled))) find(`a command in the calm is not over ${since()}: ${JSON.stringify(seen).slice(0, 900)}`);
    }

    // ---- The conversations: every word once, nobody holds one, and each goes on at both computers ----
    const once = async (when: string) => {
      await Promise.all(talks.map((t) => wordsOnce([a, b], phone, t.kind, [...t.words.keys()]).catch((e: unknown) => find(`${t.name}, ${when}: ${String((e as Error).message).slice(0, 1_200)}`))));
    };
    await once("after the storm");
    const free = async (): Promise<boolean> => {
      const { sessions } = (await phone.bearer<{ sessions: SessionSummary[] }>(a.deviceToken(), "GET", "/v1/sessions?limit=100")).body;
      const held = [...sessions.filter((x) => x.lease !== null).map((x) => x.sessionId), ...(await Promise.all([a, b].map((l) => l.control.status()))).flatMap((x) => x.leases.map((y) => y.sessionId))];
      seen = held;
      return held.length === 0;
    };
    if (!(await rests(free))) find(`somebody holds the right to write ${since()}: ${JSON.stringify(seen)}`);
    const restS = since();
    for (const seat of seats) {
      await Promise.all(talks.map((t) => t.once(seat)));
      await once(`after one more message on the ${seat.name}`);
    }
    if (!(await rests(free))) find(`somebody holds the right to write after the last messages: ${JSON.stringify(seen)}`);
    const counts = { moves: 0, second: 0 };
    for (const t of talks) {
      const all = (await hubConversations(phone, a, t.kind)).filter((c) => c.said.some((w) => t.words.has(w)));
      const { moves, second } = cameOf(t, all, finds);
      counts.moves += moves;
      counts.second += second;
    }

    // ---- The files: the same everywhere, and every text is somewhere ----
    const { hub, differs } = await equalSides(phone, ns, { name: "laptop", root: a.spacePath }, { name: "desktop", root: b.spacePath }, EQUAL_MS);
    if (differs !== "") find(`the computers and the hub differ ${since()}: ${differs}`);
    // PROOF-BEGIN
    for (const [name, root] of [["laptop", a.spacePath], ["desktop", b.spacePath], ["server", machineRoot]] as const) {
      const onDisk = localTree(root);
      const named = new Map((await git(root, "for-each-ref", "--format=%(refname) %(objectname)")).split("\n").map((x) => x.split(" ") as [string, string]));
      const noFile = [...hub.keys()].filter((p) => !onDisk.has(p));
      const wrong: string[] = [];
      for (const p of noFile) {
        const id = named.get(p.slice(`${PROJECT}/.git/`.length));
        if (id === undefined || (await idOf(`${id}\n`)) !== hub.get(p)?.contentId) wrong.push(`${p} ${id}`);
      }
      const packed = join(root, PROJECT, ".git/packed-refs");
      say(`PROOF round ${round} ${name}: the hub has ${[...hub.keys()].filter((p) => p.startsWith(`${PROJECT}/.git/refs/heads/`)).length} branch files, ${name} ${[...onDisk.keys()].filter((p) => p.startsWith(`${PROJECT}/.git/refs/heads/`)).length}; git there names ${[...named.keys()].filter((r) => r.startsWith("refs/heads/")).length} branches, packed-refs ${existsSync(packed) ? readFileSync(packed, "utf8").split("\n").filter((x) => x.includes(" refs/heads/")).length : 0}; files of the hub that are not there (the old comparison): ${noFile.length}; of these not named by git at the hub's commit: ${JSON.stringify(wrong)}; now: ${JSON.stringify(differs)}`);
      if (noFile.length > 0) say(`PROOF   such as ${noFile.slice(0, 6).join(", ")}`);
    }
    // PROOF-END
    // The server holds the whole folder.
    const onServer = await equalSides(phone, ns, { name: "laptop", root: a.spacePath }, { name: "server", root: machineRoot }, EQUAL_MS);
    if (onServer.differs !== "") find(`the server differs ${since()}: ${onServer.differs}`);
    const equalS = since();
    for (const [path, e] of hub) {
      const file = join(a.spacePath, path);
      if (typeof e.contentId === "string" && existsSync(file) && (await idOf(readFileSync(file))) !== e.contentId) find(`${path} has other bytes in the hub than on the computers`);
    }
    await new Kept(phone, ns, hub, finds).all(written, round);
    for (const l of [a, b]) {
      try {
        await git(l.spacePath, "fsck", "--connectivity-only");
        for (const c of commits) if ((await git(l.spacePath, "for-each-ref", "--contains", c, "refs/heads")) === "") find(`the commit ${c.slice(0, 8)} is on no branch on ${l.o.deviceName}`);
      } catch (e) {
        find(`the repository on ${l.o.deviceName} is not whole: ${String((e as { stderr?: string }).stderr ?? e).trim().slice(0, 300)}`);
      }
    }

    // ---- The commands, the server, and what a person would have to answer ----
    const done = jobs.judge(t0, await jobs.views(), finds);
    const told = holding(join(s.runDir, "m"), talks.flatMap((t) => [t.name, t.sid]).filter((x) => x !== ""));
    if (told.length > 0) find(`the server has something of a conversation: ${told.slice(0, 4).join(", ")}`);
    const { guards } = (await phone.web<{ guards: unknown[] }>("GET", "/v1/guards?state=all")).body;
    if (guards.length > 0) find(`the hub asks: ${JSON.stringify(guards).slice(0, 500)}`);
    const status = (await phone.status()) as { warnings?: { code: string; message: string }[] };
    for (const w of status.warnings ?? []) {
      if (w.code === "security_event") continue; // news of the setup, and nothing to answer
      if (w.code === "conflict_branch") noted("two commits on one branch", w.message);
      else if (w.code === "delete_kept" && w.message.startsWith("Deleting shared/")) noted("a delete that met a newer text", w.message);
      else find(`a warning is left: ${w.code} ${w.message}`);
    }
    for (const l of [a, b]) {
      const own = await l.control.status();
      if (own.guards.length > 0) find(`${l.o.deviceName} asks: ${JSON.stringify(own.guards).slice(0, 300)}`);
      const busy = own.spaces.filter((x) => x.state !== "idle" || x.pendingUploads > 0 || x.pendingDownloads > 0);
      if (busy.length > 0) find(`${l.o.deviceName} is not in sync at the end: ${JSON.stringify(busy).slice(0, 300)}`);
    }
    if (existsSync(s.agentStarts)) find(`an agent was started: ${readFileSync(s.agentStarts, "utf8").trim()}`);

    const had = {
      ...work({ ...counts, jobs: done }),
      "copies of a conflict": [...hub.keys()].filter((p) => CONFLICT_COPY.test(p)).length,
      commits: commits.length,
    };
    say(`round ${round}, ${lasted} s: ${Object.entries(had).map(([what, k]) => `${k} ${what}`).join(", ")}; at rest ${restS}, equal ${equalS}; ${finds.broken.length} broken`);
    for (const line of finds.lines()) say(line);
    for (const what of lacks(had)) find(`this was no storm: ${what}`);
  }
  const { broken } = finds;
  if (broken.length > 0) throw new Error(`the storm with seed ${SEED} broke ${broken.length} promises:\n- ${broken.join("\n- ")}\nRun it again: ${again(SEED, "stress/typed-storm.test.ts")}`);
});
