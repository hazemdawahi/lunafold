// The storm: the real programs do ordinary work while a list of faults falls on them, and at the end one checker asks the
// owner's questions: is every byte that anybody wrote somewhere, are all sides equal, did every message run once, did two
// agents ever work on one session at a time, did every cut reply go on, did a session bounce, is every session at rest,
// and in the permission mode that was picked?
//
// The work: four sessions get messages, a person edits files, a phone saves files, both write the same files, and a
// program rewrites four files all the time. The faults: the hub, the laptop or the machine killed; the laptop or the
// machine frozen, the laptop asleep; the network of one side cut, slow, stalled, half open or reset again and again; the
// sessions moved by picks, now and at the end of the reply, in both directions.
//
// The seed makes the lists of faults and of work, each from a stream of its own, so the same seed gives the same lists
// however fast the computer is. What meets what still differs from run to run. A failure prints the seed and the command
// that runs it again. A fault that the storm finds gets a fixed case of its own in e2e/chaos/.
//
//   LUNAFOLD_STORM_SEED      the seed (the fixed one of `make chaos` by default)
//   LUNAFOLD_STORM_ROUNDS    rounds, each with everything healed and checked at its end (1)
//   LUNAFOLD_STORM_ROUND_S   how long work and faults last in a round (60)
import { existsSync, mkdirSync, readFileSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { createHash } from "node:crypto";
import { join } from "node:path";
import { afterAll, it } from "vitest";
import { contentIdOf } from "../../contracts/ts/src/files-service.ts";
import { busyProgram } from "../chaos/lib/busy-program.ts";
import { groupsOf, killLaptop, signalGroups } from "../chaos/lib/power-faults.ts";
import { machineUp, makeWorld, summary, type World } from "../chaos/lib/power-world.ts";
import { startProxy, type FaultProxy } from "../chaos/lib/proxy.ts";
import { epochsWithTwoRunners } from "../chaos/lib/sessions-checks.ts";
import { harnessEnv } from "../src/paths.ts";
import type { CanonicalEvent, Entry } from "../src/phone.ts";
import { findTranscript, localTree, messageCopies, renderMap, sameTree } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SEED = Number(process.env.LUNAFOLD_STORM_SEED ?? 1);
const ROUNDS = Number(process.env.LUNAFOLD_STORM_ROUNDS ?? 1);
const ROUND_S = Number(process.env.LUNAFOLD_STORM_ROUND_S ?? 60);
/** Everything healed: leases run out, machines start, waiting messages run. Then the last files travel. */
const REST_MS = 240_000;
const EQUAL_MS = 120_000;
/** The mode each session is picked into, and how much each mode allows. */
const PICKED = ["default", "acceptEdits", "plan", "default"];
const ALLOWS = ["plan", "default", "acceptEdits", "auto", "bypassPermissions"];
/** A session that is granted more often than this in 20 s goes back and forth. */
const GRANTS_IN_20_S = 8;
/** Two beats of one reply are at most 500 ms apart: after more than this it was frozen in between. */
const BEAT_GAP_MS = 2_000;
/** An agent whose turn is cut writes on for at most this long, like a program that needs a moment to end (`asks` below). */
const WRITES_ON_MS = 1_500;
/** A machine that wakes up without its lease needs a moment to cut its agent's turn, and then the agent still writes on. */
const TOGETHER_MS = WRITES_ON_MS + 1_000;
/** With less than this in a minute there was no storm, and nothing was shown. Only the fixed round always cuts a reply. */
const LEAST = { "messages that ran": 12, beats: 120, moves: 1, "replies cut": SEED === 1 ? 1 : 0 };

// ---- Chance, by the seed ----

/** Numbers from 0 to 1, the same ones for the same seed and name (mulberry32). */
function stream(name: string): () => number {
  let a = createHash("sha256").update(`${SEED} ${name}`).digest().readUInt32LE();
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = Math.imul(a ^ (a >>> 15), a | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}
const between = (r: () => number, lo: number, hi: number) => lo + r() * (hi - lo);
const pick = <T>(r: () => number, xs: readonly T[]): T => xs[Math.floor(r() * xs.length)] as T;

/** One fault: when it falls and how long it holds, in seconds after the round began, and which session or half it is about. */
interface Fault {
  at: number;
  lane: string;
  what: string;
  hold: number;
  session: number;
}

/** What can happen to each part, one thing at a time: the gaps between two, and how long each holds. */
const LANES: Record<string, { gap: [number, number]; kinds: Record<string, [number, number]> }> = {
  laptop: { gap: [6, 30], kinds: { kill: [0.2, 15], freeze: [1, 75], sleep: [2, 60] } },
  server: { gap: [6, 30], kinds: { kill: [0.2, 15], freeze: [1, 75] } },
  hub: { gap: [15, 45], kinds: { kill: [0, 12] } },
  "laptop's network": { gap: [5, 30], kinds: { reset: [0, 0], "half open": [0, 0], partition: [1, 70], slow: [1, 25], stall: [1, 25], lossy: [1, 25] } },
  "server's network": { gap: [5, 30], kinds: { reset: [0, 0], "half open": [0, 0], partition: [1, 70], slow: [1, 25], stall: [1, 25], lossy: [1, 25] } },
  move: { gap: [2, 9], kinds: { "to the laptop, now": [0, 0], "to the server, now": [0, 0], "to the laptop, at the end": [0, 0], "to the server, at the end": [0, 0] } },
};

function faultsOf(round: number): Fault[] {
  return Object.entries(LANES).flatMap(([lane, { gap, kinds }]) => {
    const r = stream(`round ${round} ${lane}`);
    const list: Fault[] = [];
    for (let at = between(r, 2, gap[1]); at < ROUND_S; ) {
      const what = pick(r, Object.keys(kinds));
      const hold = between(r, ...(kinds[what] as [number, number]));
      list.push({ at, lane, what, hold, session: Math.floor(r() * PICKED.length) });
      at += hold + between(r, ...gap);
    }
    return list;
  }).sort((a, b) => a.at - b.at);
}

// ---- What was written ----

/** One line of the beacon that `fake:work` keeps outside the workspace (contracts/agents.md §6). */
interface Beat {
  t: number;
  run: string;
  sid: string;
  cwd: string;
  mode: string;
  label: string;
  i: number;
  what: "start" | "wrote" | "late" | "cut" | "done";
}

const idOf = (text: string) => contentIdOf([{ sha256: createHash("sha256").update(text).digest("hex"), size: Buffer.byteLength(text) }]);

let proxies: { laptop: FaultProxy; server: FaultProxy } | null = null;
afterAll(async () => {
  await proxies?.laptop.close();
  await proxies?.server.close();
});

if (gate.binaries === null) {
  it.skip(`the storm waits for: ${gate.missing.join("; ")}`, () => {});
}

const stack = gate.binaries === null ? null : useStack(async () => {
  proxies = { laptop: await startProxy({ port: env.portBase + 30, targetPort: env.portBase }), server: await startProxy({ port: env.portBase + 31, targetPort: env.portBase }) };
  return startStack({ env, binaries: gate.binaries, laptopRouterUrl: proxies.laptop.httpsUrl(), runnerRouterUrl: proxies.server.httpsUrl(), slowInstallMs: 1_500 });
});

it.skipIf(stack === null)(`the storm, seed ${SEED}`, { timeout: 120_000 + ROUNDS * (ROUND_S * 1000 + 75_000 + REST_MS + EQUAL_MS + 60_000) }, async () => {
  const s = stack!();
  const w: World = await makeWorld(s);
  const { laptop: lapNet, server: serverNet } = proxies!;
  const ns = s.spaceNs;
  const space = w.laptop.spacePath;
  const beacon = join(s.runDir, "beats.log");
  const beats = (): Beat[] => (existsSync(beacon) ? readFileSync(beacon, "utf8").split("\n").filter((l) => l !== "").map((l) => JSON.parse(l) as Beat) : []);
  const say = (text: string) => console.info(`[storm] ${text}`);
  const again = `cd e2e && LUNAFOLD_STORM_SEED=${SEED} LUNAFOLD_STORM_ROUNDS=${ROUNDS} LUNAFOLD_STORM_ROUND_S=${ROUND_S} npm run test:chaos -- stress/storm.test.ts`;
  /** What must not be, and what is worth a line. */
  const broken: string[] = [];
  const notes = new Map<string, string[]>();
  const noted = (what: string, which: string) => void notes.set(what, [...(notes.get(what) ?? []), which]);

  // ---- The start: a project on every side, and four sessions in it, two on each side ----
  mkdirSync(join(space, "proj"), { recursive: true });
  writeFileSync(join(space, "proj/README.md"), "the project\n");
  await machineUp(w);
  await waitFor("the project is on every side", async () => ((await w.phone.tree(ns)).has("proj/README.md") && existsSync(join(w.machineRoot, "proj/README.md")) ? true : undefined), { timeoutMs: 60_000, intervalMs: 500 });
  const sids = await Promise.all(PICKED.map(async (mode, k) => {
    const req = await w.phone.createSession(s.space.spaceId, `fake:echo ready ${k}`, "proj", mode, k % 2 === 0 ? w.laptopId : w.machineId);
    return waitFor(`session ${k}`, async (seen) => {
      const r = await w.phone.sessionRequest(req.requestId);
      seen.value = r;
      return r.state === "created" && r.sessionId !== null ? r.sessionId : undefined;
    }, { timeoutMs: 60_000 });
  }));
  const name = (sid: string) => `session ${sids.indexOf(sid)}`;

  /** The last text of each file that only one writer touches (null: deleted), and of each writer of the shared ones. */
  const own = new Map<string, string | null>();
  const shared = new Map<string, string>();
  /** Every message that the hub took: its label, which the beacon and the conversation carry. */
  const messages = new Map<string, { sid: string; label: string }>();

  for (let round = 1; round <= ROUNDS; round++) {
    const faults = faultsOf(round);
    say(`seed ${SEED}, round ${round} of ${ROUNDS}: ${faults.map((f) => `${f.at.toFixed(0)}s ${f.lane} ${f.what}${f.lane === "move" ? ` (session ${f.session})` : f.hold > 0 ? ` for ${f.hold.toFixed(0)}s` : ""}`).join("; ")}`);
    const t0 = Date.now();
    const on = () => Date.now() < t0 + ROUND_S * 1000;
    const unanswered: string[] = [];
    /** The answer may fail while the hub or a side is down. What must hold is asked at the end. */
    const attempt = async (what: string, f: () => Promise<unknown>): Promise<boolean> => {
      try {
        await f();
        return true;
      } catch (e) {
        unanswered.push(`${((Date.now() - t0) / 1000).toFixed(0)}s ${what}: ${String((e as Error).message).slice(0, 140)}`);
        return false;
      }
    };
    const find = (what: string) => void broken.push(`round ${round}: ${what}`);
    let n = 0;

    // ---- Work ----
    let atTheLaptop = true; // nobody types at a laptop that sleeps
    const program = busyProgram(join(space, `busy/r${round}`));
    const person = async () => {
      const r = stream(`round ${round} person`);
      while (on()) {
        await sleep(200);
        if (!atTheLaptop) continue;
        const dir = pick(r, ["hand", "proj/h"]);
        const path = `${dir}/r${round}-f${Math.floor(r() * 12)}.txt`;
        const file = join(space, path);
        const does = r();
        mkdirSync(join(space, dir), { recursive: true });
        if (does < 0.12 && existsSync(file)) {
          rmSync(file);
          own.set(path, null);
        } else if (does < 0.2 && existsSync(file)) {
          const to = `${dir}/r${round}-m${n++}.txt`;
          renameSync(file, join(space, to));
          own.set(to, own.get(path) ?? readFileSync(join(space, to), "utf8"));
          own.set(path, null);
        } else {
          const text = `${path} ${n++} ${"x".repeat(Math.floor(r() * 3000))}\n`;
          writeFileSync(file, text);
          own.set(path, text);
        }
        if (r() < 0.15) {
          const both = `shared/r${round}-s${Math.floor(r() * 5)}.txt`;
          const text = `person ${both} ${n++}\n`;
          mkdirSync(join(space, "shared"), { recursive: true });
          writeFileSync(join(space, both), text);
          shared.set(`person ${both}`, text);
        }
      }
    };
    const phone = async () => {
      const r = stream(`round ${round} phone`);
      while (on()) {
        await sleep(between(r, 800, 3_000));
        const dir = r() < 0.6 ? "phone" : "shared";
        const path = `${dir}/r${round}-${dir === "phone" ? `p${Math.floor(r() * 8)}` : `s${Math.floor(r() * 5)}`}.txt`;
        const text = `phone ${path} ${n++}\n`;
        const saved = await attempt("a save", async () => {
          await s.dav.request("MKCOL", dir, { collection: true });
          const res = await s.dav.put(path, text);
          if (res.status < 200 || res.status >= 300) throw new Error(`${path}: ${res.status}`);
        });
        if (saved && dir === "shared") shared.set(`phone ${path}`, text);
        else if (saved) own.set(path, text);
        else own.delete(path); // nobody was told that it is saved
      }
    };
    const asks = async (sid: string, k: number) => {
      const r = stream(`round ${round} messages ${k}`);
      for (let i = 0; on(); i++) {
        await sleep(between(r, 1_000, 9_000));
        const label = `r${round}s${k}n${i}`;
        const work = `${Math.floor(between(r, 4, 20))} ${Math.floor(between(r, 150, 500))} ${Math.floor(between(r, 0, WRITES_ON_MS))}`;
        if (on()) await attempt("a message", async () => messages.set((await w.phone.prompt(sid, `fake:echo start ${label}\nfake:work ${beacon} ${label} ${work}\nfake:echo end ${label}`)).prompt.promptId, { sid, label }));
      }
    };

    // ---- Looks while it storms ----
    const grants = new Map<string, { t: number; epoch: number }[]>(sids.map((sid) => [sid, []]));
    let storming = true;
    const looks = async () => {
      while (storming) {
        await sleep(1_000);
        for (const sid of sids) await summary(w, sid).then((ss) => grants.get(sid)!.push({ t: Date.now(), epoch: ss.epoch }), () => undefined);
      }
    };
    /** After every kill: no session is in a mode that allows more than the picked one. */
    const modes = async (after: string) => {
      for (const [k, sid] of sids.entries()) {
        await attempt("a look at the modes", async () => {
          const ss = await w.phone.session(sid);
          for (const mode of [ss.agentModeId, ss.wantedAgentModeId]) {
            if (mode != null && ALLOWS.indexOf(mode) > ALLOWS.indexOf(PICKED[k] as string)) find(`the mode of session ${k} is ${mode} after ${after}, picked was ${PICKED[k]}`);
          }
        });
      }
    };

    // ---- Faults ----
    const holds = (f: Fault) => sleep(f.hold * 1000);
    const frozen = async (f: Fault, pid: number) => {
      const groups = groupsOf(pid);
      signalGroups([...groups].reverse(), "SIGSTOP"); // the agents first: none writes on while its daemon stops
      await holds(f);
      signalGroups(groups, "SIGCONT");
    };
    const network = async (f: Fault, p: FaultProxy) => {
      if (f.what === "reset") p.reset();
      else if (f.what === "half open") p.halfOpen();
      else if (f.what === "lossy") {
        const r = stream(`round ${round} ${f.lane} ${f.at}`);
        for (const end = Date.now() + f.hold * 1000; Date.now() < end; await sleep(between(r, 300, 3_000))) {
          const half = r() < 0.5 ? 0 : 1;
          p.reset((l) => l.id % 2 === half);
        }
      } else {
        if (f.what === "partition") p.partition();
        else if (f.what === "slow") p.slow(30_000);
        else p.stall();
        await holds(f);
        p.heal();
      }
    };
    const strikes: Record<string, (f: Fault) => Promise<void>> = {
      laptop: async (f) => {
        if (f.what === "kill") {
          await killLaptop(w.laptop);
          await holds(f);
          await attempt("the laptop's start", () => w.laptop.start());
          return modes("the laptop was killed");
        }
        atTheLaptop = false;
        if (f.what === "sleep") {
          await attempt("the laptop's sleep", () => w.laptop.control.power("will_sleep"));
          await attempt("the laptop's network", () => w.laptop.control.network(false));
        }
        program.kill("SIGSTOP");
        await frozen(f, w.laptop.daemon!.pid as number);
        program.kill("SIGCONT");
        if (f.what === "sleep") {
          await attempt("the laptop's network", () => w.laptop.control.network(true));
          await attempt("the laptop's wake", () => w.laptop.control.power("did_wake"));
        }
        atTheLaptop = true;
      },
      server: async (f) => {
        const p = w.provider.current;
        if (p === null || !p.running) return; // it starts again when somebody needs it
        if (f.what === "freeze") return frozen(f, p.pid as number);
        signalGroups(groupsOf(p.pid as number), "SIGKILL");
        await holds(f);
        await attempt("the server's start", () => w.phone.machineAction("start", {}, [200, 202, 409]));
        await modes("the server was killed");
      },
      hub: async (f) => {
        await s.router.kill();
        await holds(f);
        await s.router.start();
        await modes("the hub was killed");
      },
      "laptop's network": (f) => network(f, lapNet),
      "server's network": (f) => network(f, serverNet),
      // A pick may be refused: the server is off, the conversation is not there yet. The session stays where it is then.
      move: async (f) => void (await attempt("a pick", () => w.phone.runOn(sids[f.session] as string, f.what.includes("laptop") ? w.laptopId : w.machineId, f.what.endsWith("now") ? "now" : "turn_end", [409, 503]))),
    };
    const lane = async (which: string) => {
      for (const f of faults.filter((x) => x.lane === which)) {
        await sleep(Math.max(0, t0 + f.at * 1000 - Date.now()));
        await strikes[which]!(f);
      }
    };
    const looking = looks();
    await Promise.all([person(), phone(), ...sids.map(asks), ...Object.keys(LANES).map(lane)]);

    // ---- Everything is well again: all come to rest ----
    program.kill("SIGKILL");
    lapNet.heal();
    serverNet.heal();
    const healed = Date.now();
    const since = () => `${((Date.now() - healed) / 1000).toFixed(0)} s after everything was well again`;
    let seen: unknown = null;
    const look = async (): Promise<boolean> => {
      if (!w.laptop.daemon!.running) await w.laptop.start();
      if (w.provider.current === null) await w.phone.machineAction("start", {}, [200, 202, 409]);
      const all = await Promise.all(sids.map((sid) => summary(w, sid)));
      seen = all.map((x) => [x.state, x.pausedReason, x.errorReason, x.where, x.queueLength]);
      return all.every((x) => x.state === "idle" && x.queueLength === 0) && (await w.laptop.control.status()).router.connected;
    };
    let atRest = false;
    while (!atRest && Date.now() < healed + REST_MS) {
      atRest = await look().catch((e: unknown) => ((seen = String(e).slice(0, 200)), false));
      if (!atRest) await sleep(1_000);
    }
    const restS = since();
    if (!atRest) find(`not every session is at rest ${restS}: ${JSON.stringify(seen)}`);
    storming = false;
    await looking;

    // ---- All sides are equal ----
    let hub = new Map<string, Entry>();
    let differs = "";
    const names = (x: Iterable<string>) => [...x].sort().join("\n");
    for (const end = Date.now() + EQUAL_MS; ; await sleep(2_000)) {
      try {
        hub = await w.phone.tree(ns);
        const [l, m] = [localTree(space), localTree(w.machineRoot)];
        const few = (from: Iterable<string>, not: { has(k: string): boolean }) => [...from].filter((k) => !not.has(k)).slice(0, 4);
        differs = sameTree(l, m) && names(hub.keys()) === names(l.keys()) ? "" : JSON.stringify({
          laptopNotHub: few(l.keys(), hub), hubNotLaptop: few(hub.keys(), l), serverNotHub: few(m.keys(), hub), hubNotServer: few(hub.keys(), m),
          otherBytes: [...l].filter(([k, v]) => m.has(k) && m.get(k) !== v).map(([k]) => k).slice(0, 4),
        });
      } catch (e) {
        differs = String(e).slice(0, 200); // a file went away under the walk
      }
      if (differs === "" || Date.now() > end) break;
    }
    const equalS = since();
    if (differs !== "") find(`the sides differ ${equalS}: ${differs}`);

    // ---- Every byte is somewhere: at its path, in a copy, or in the file's history ----
    const contents = new Map([...hub].flatMap(([p, e]) => (typeof e.contentId === "string" ? [[p, e.contentId] as const] : [])));
    const anywhere = new Set(contents.values());
    const inHistory = async (path: string, id: string): Promise<boolean> => {
      for (let before = ""; ; ) {
        const r = await w.phone.web<{ versions: { entry: { contentId?: string } | null }[]; nextBeforeSeq?: number | null }>("GET", `/v1/ns/${ns}/history?path=${encodeURIComponent(path)}&limit=100${before}`, undefined, [404]);
        if (r.status === 404) return false;
        if (r.body.versions.some((v) => v.entry?.contentId === id)) return true;
        if (r.body.nextBeforeSeq == null) return false;
        before = `&beforeSeq=${r.body.nextBeforeSeq}`;
      }
    };
    const kept = async (path: string, text: string, who: string): Promise<void> => {
      const id = await idOf(text);
      if (contents.get(path) === id) return;
      if (anywhere.has(id)) noted("in a copy", path);
      else if (await inHistory(path, id)) noted("in the history", path);
      else find(`${path}: the last text of ${who} is nowhere (${text.slice(0, 40).trim()})`);
    };
    const mine = beats().filter((b) => b.label.startsWith(`r${round}s`));
    const side = (b: Beat) => (b.cwd.startsWith(w.machineRoot) ? "server" : "laptop");
    for (const [path, text] of own) {
      if (!path.includes(`/r${round}-`)) continue;
      if (text !== null) await kept(path, text, "its only writer");
      else if (contents.has(path)) noted("a delete undone", path);
    }
    for (const [key, text] of shared) {
      const [who = "", path = ""] = key.split(" ");
      if (path.startsWith(`shared/r${round}-`)) await kept(path, text, `the ${who}`);
    }
    for (const b of mine) {
      if (b.what !== "wrote" && b.what !== "late") continue;
      const file = `${b.what === "late" ? "l" : "t"}${String(b.i).padStart(3, "0")}.md`;
      await kept(`proj/work/${b.label}/${file}`, `${b.label} ${file}`, `the agent on the ${side(b)}`);
    }

    // ---- The agents: who worked when, in which mode ----
    const runs = new Map<string, Beat[]>();
    for (const b of mine) runs.set(b.run, [...(runs.get(b.run) ?? []), b]);
    const spans = [...runs.values()].flatMap((list) => {
      const out = [{ b: list[0] as Beat, from: list[0]!.t, to: list[0]!.t }];
      for (const b of list) {
        if (b.t - out.at(-1)!.to > BEAT_GAP_MS) out.push({ b, from: b.t, to: b.t });
        else out.at(-1)!.to = b.t;
      }
      return out;
    });
    for (const [i, x] of spans.entries()) {
      for (const y of spans.slice(i + 1)) {
        const together = Math.min(x.to, y.to) - Math.max(x.from, y.from);
        if (x.b.sid !== y.b.sid || x.b.run === y.b.run || together <= 0) continue;
        if (together > TOGETHER_MS) find(`two agents worked on ${name(x.b.sid)} for ${(together / 1000).toFixed(1)} s: ${x.b.label} on the ${side(x.b)} and ${y.b.label} on the ${side(y.b)}`);
        else noted("two agents for a moment", `${x.b.label} on the ${side(x.b)} and ${y.b.label} on the ${side(y.b)}, ${together} ms`);
      }
    }
    for (const [b] of runs.values()) {
      const picked = PICKED[sids.indexOf(b!.sid)] as string;
      if (ALLOWS.indexOf(b!.mode) > ALLOWS.indexOf(picked)) find(`${b!.label} ran in the mode ${b!.mode} on the ${side(b!)}, picked was ${picked}`);
    }

    // ---- The messages and the cut replies ----
    let cuts = 0;
    let sentAgain = 0;
    let moves = 0;
    for (const sid of sids) {
      const events: CanonicalEvent[] = await w.phone.allEvents(sid);
      for (const two of epochsWithTwoRunners(events)) find(`${name(sid)}: two devices wrote in ${two}`);
      const rendered = renderMap(events);
      const starts = events.filter((e) => e.type === "turn.started");
      moves += events.filter((e) => e.type === "handoff" && Number(e.ts) >= t0).length;
      const ss = await summary(w, sid);
      const conversation = findTranscript(ss.lastHolderDeviceId === w.laptopId ? w.laptop.claudeConfigDir : w.runner.claudeConfigDir, sid);
      const told = conversation === null ? "" : readFileSync(conversation, "utf8");
      const runsOf = (label: string) => [...runs.values()].filter((r) => r[0]!.label === label);
      const finished = (label: string) => runsOf(label).some((r) => r.at(-1)!.what === "done");
      const ends = events.filter((e) => e.type === "turn.ended");
      // The stand-in goes on by itself with this one line, and is done with that. The line can come with the next holder, so
      // its time says to which reply it belongs.
      const byItself = (start: CanonicalEvent): boolean => {
        const i = ends.findIndex((e) => e.data.turnId === start.data.turnId);
        const from = Number(ends[i - 1]?.ts ?? 0);
        const to = Number(ends[i]?.ts ?? Infinity);
        return events.some((e) => e.type === "acp.update" && Number(e.ts) > from && Number(e.ts) <= to && JSON.stringify(e.data).includes("Continuing the interrupted turn."));
      };

      for (const [id, m] of messages) {
        if (m.sid !== sid || !m.label.startsWith(`r${round}s`)) continue;
        const ran = runsOf(m.label).length;
        // Sent again as the message of a cut reply. Or from the queue, when it was the second one that no device had stored
        // (modes.md §7): then its reply before was cut, and the hub has no copy of it yet.
        const replies = starts.filter((e) => e.data.promptId === id);
        const wasCut = (e: CanonicalEvent | undefined) => ends.some((end) => end.data.turnId === e?.data.turnId && ["handoff", "lease_lost"].includes(String(end.data.stopReason)));
        const fromQueue = (e: CanonicalEvent, i: number) => e.data.source === "viewer" && wasCut(replies[i - 1]) && messageCopies(events.filter((x) => x.seq < e.seq), id).length === 0;
        const resent = replies.filter((e, i) => (e.data.source === "continuation" && e.data.prompt === null && !byItself(e)) || fromQueue(e, i)).length;
        sentAgain += resent;
        if (ran > 1 + resent) find(`${m.label} ran ${ran} times (${runsOf(m.label).map((r) => side(r[0]!)).join(", ")}), and was sent again ${resent} times`);
        if (!told.includes(`start ${m.label}\\n`) && !finished(m.label)) find(`${m.label} is gone: it did not finish, and the conversation does not have it (its reply started ${starts.filter((e) => e.data.promptId === id).length} times)`);
        if (messageCopies(rendered, id).length > 1) find(`${m.label} shows ${messageCopies(rendered, id).length} times on the phone`);
      }
      for (const end of ends) {
        if (!["handoff", "lease_lost"].includes(String(end.data.stopReason)) || Number(end.ts) < t0) continue;
        const cut = starts.find((e) => e.data.turnId === end.data.turnId);
        const label = messages.get(String(cut?.data.promptId))?.label;
        // A reply that goes on with Lunafold's own prompt, or by itself, is over at once here, and one that finished has
        // nothing left: its end only came too late.
        if (label === undefined || finished(label) || (cut!.data.source === "continuation" && cut!.data.prompt !== null) || byItself(cut!)) continue;
        cuts++;
        const next = starts.find((e) => e.seq > end.seq);
        if (next === undefined && atRest) find(`the cut reply to ${label} never went on (event ${end.seq}, ${String(end.data.stopReason)})`);
        else if (next !== undefined && next.data.source !== "continuation" && next.data.promptId !== cut!.data.promptId) find(`a message went before the cut reply to ${label} (event ${end.seq}, ${String(end.data.stopReason)}; then ${messages.get(String(next.data.promptId))?.label ?? "?"})`);
      }
      const seenGrants = grants.get(sid)!;
      const most = Math.max(0, ...seenGrants.map((a) => Math.max(...seenGrants.filter((b) => b.t >= a.t && b.t <= a.t + 20_000).map((b) => b.epoch)) - a.epoch));
      if (most > GRANTS_IN_20_S) find(`${name(sid)} bounced: ${most} grants in 20 s`);
    }
    const had = { "messages that ran": new Set(mine.map((b) => b.label)).size, beats: mine.filter((b) => b.what !== "start").length, moves, "replies cut": cuts };
    for (const [what, least] of Object.entries(LEAST)) {
      if (had[what as keyof typeof had] < (least * ROUND_S) / 60) find(`this was no storm: only ${had[what as keyof typeof had]} ${what}`);
    }
    say(`round ${round}: ${[...messages.values()].filter((m) => m.label.startsWith(`r${round}s`)).length} messages, ${Object.entries(had).map(([what, k]) => `${k} ${what}`).join(", ")}, ${sentAgain} sent again; at rest ${restS}, equal ${equalS}; ${broken.length} broken`);
    for (const [what, list] of notes) say(`  ${what}: ${list.length}, such as ${list.slice(0, 5).join("; ")}`);
    if (unanswered.length > 0) say(`  no answer to ${unanswered.length}: ${unanswered.slice(0, 8).join("; ")}`);
  }
  if (broken.length > 0) throw new Error(`the storm with seed ${SEED} broke ${broken.length} promises:\n- ${broken.join("\n- ")}\nRun it again: ${again}`);
});
