// Chaos, terminal (reliability audit of December 19, finding U1 and test plan case T3; contracts/handoff.md §2.2,
// D-146): a plain `claude` in a terminal gets every lease through its hooks, and the router answers such a request
// with the lease alone, which nothing prepares. Before D-146 the laptop's sync waited for that preparation: from its
// second lease on (after the first sleep or idle release) nothing of the session reached the router until that lease
// was given back, and a laptop that lost power in such a turn left the router, and the machine that continued, with
// the conversation as of the first sleep. Since D-146 a lease right after the laptop's own needs no preparation.
//
// T2 is a terminal's reply that a network cut leaves without its lease, beside two from the phone (state.md §8.2, D-407,
// D-408): once the owner continued a session on the machine, the file sync takes its late files for conflict copies and
// what a person does then for his own. Of the session that waited for the laptop, nothing becomes a copy (D-450).
//
// Both tests play the terminal themselves, as the real Claude Code does it (claude-state.md §3, §4; agents.md §4.1): it
// writes the live-session registry file with its own pid, calls `lunafold hook <Event>` as its child (the hook's
// parent is the terminal's claude) and appends the transcript records. The stand-in `claude` of the harness is never
// started, and the real Claude Code never runs.
import { spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { appendFileSync, existsSync, mkdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import type { Laptop } from "../src/instances.ts";
import { harnessEnv } from "../src/paths.ts";
import { agentText, CONFLICT_COPY, continueOnMachine, findTranscript, sha256, step } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { killLaptop } from "./lib/power-faults.ts";
import { EXPIRY_MS, HANDOFF_MS, laptopPresent, machineUp, makeWorld, sameUnder, settled, summary, SYNC_MS, warnings } from "./lib/power-world.ts";
import { agentsOf } from "./lib/sessions-faults.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);

if (gate.binaries === null) {
  it.skip(`chaos terminal waits for: ${gate.missing.join("; ")}`, () => {});
}

/** A plain `claude` in a terminal of the laptop, in a folder of the space: one session, played by this process. */
class Terminal {
  readonly sid = randomUUID();
  readonly cwd: string;
  readonly transcript: string;
  private readonly registry: string;
  private parent: string | null = null;

  constructor(
    private readonly laptop: Laptop,
    private readonly lunafold: string,
    folder = "",
  ) {
    this.cwd = realpathSync(join(laptop.spacePath, folder));
    // state.md §16: every UTF-16 code unit of the folder outside [A-Za-z0-9] becomes "-".
    this.transcript = join(laptop.claudeConfigDir, "projects", this.cwd.normalize("NFC").replace(/[^A-Za-z0-9]/g, "-"), `${this.sid}.jsonl`);
    this.registry = join(laptop.claudeConfigDir, "sessions", `${process.pid}.json`);
  }

  /** `lunafold hook <event>` with the hook input on stdin, as a child of this process. */
  hook(event: string, extra: Record<string, unknown> = {}): Promise<{ code: number | null; stdout: string; stderr: string }> {
    const input = JSON.stringify({ session_id: this.sid, transcript_path: this.transcript, cwd: this.cwd, hook_event_name: event, ...extra });
    return new Promise((resolve, reject) => {
      const child = spawn(this.lunafold, ["hook", event], { env: this.laptop.env(), cwd: this.cwd, stdio: ["pipe", "pipe", "pipe"] });
      let stdout = "";
      let stderr = "";
      const timer = setTimeout(() => child.kill("SIGKILL"), 30_000);
      child.stdout.on("data", (c: Buffer) => (stdout += c.toString("utf8")));
      child.stderr.on("data", (c: Buffer) => (stderr += c.toString("utf8")));
      child.on("error", reject);
      child.on("close", (code) => {
        clearTimeout(timer);
        resolve({ code, stdout, stderr });
      });
      child.stdin.end(`${input}\n`);
    });
  }

  /** claude starts: the registry file that names this process, then the SessionStart hook. */
  async start(): Promise<void> {
    mkdirSync(dirname(this.registry), { recursive: true, mode: 0o700 });
    writeFileSync(this.registry, `${JSON.stringify({ pid: process.pid, sessionId: this.sid, cwd: this.cwd, entrypoint: "cli" })}\n`, { mode: 0o600 });
    const r = await this.hook("SessionStart", { source: "startup" });
    expect(r.code, `SessionStart hook: ${r.stderr}`).toBe(0);
  }

  private record(type: "user" | "assistant", message: Record<string, unknown>): void {
    const uuid = randomUUID();
    const rec = { parentUuid: this.parent, isSidechain: false, userType: "external", cwd: this.cwd, sessionId: this.sid, version: "2.1.347", type, uuid, timestamp: new Date().toISOString(), message };
    mkdirSync(dirname(this.transcript), { recursive: true, mode: 0o700 });
    appendFileSync(this.transcript, `${JSON.stringify(rec)}\n`, { mode: 0o600 });
    this.parent = uuid;
  }

  /**
   * One prompt typed in the terminal: the UserPromptSubmit hook, then the prompt and the reply in the transcript.
   * `ends` calls the Stop hook; without it the reply is still running.
   */
  async turn(prompt: string, reply: string, ends: boolean): Promise<void> {
    const r = await this.hook("UserPromptSubmit", { prompt });
    expect(r.code, `the prompt was blocked: ${r.stdout} ${r.stderr}`).toBe(0);
    expect(r.stdout, "the hook let the prompt through").not.toContain('"block"');
    this.record("user", { role: "user", content: prompt });
    this.record("assistant", { id: `msg_${randomUUID().replaceAll("-", "")}`, type: "message", role: "assistant", model: "fake", content: [{ type: "text", text: reply }], stop_reason: ends ? "end_turn" : null });
    if (ends) expect((await this.hook("Stop")).code, "Stop hook").toBe(0);
  }

  /** The terminal is gone with the laptop. */
  close(): void {
    rmSync(this.registry, { force: true });
  }
}

describe.skipIf(gate.binaries === null)("chaos terminal: a plain claude in a terminal of the laptop", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("T2 the network is gone past the lease in the middle of a terminal's reply and of two from the phone: the late files of those the machine went on with are conflict copies, a person's edits and the third one's are not", async () => {
    const w = await makeWorld(stack());
    const { laptop, phone } = w;
    const fromPhone = ["t2-phone", "t2-waits"];
    const dirs = ["t2-terminal", ...fromPhone];
    const at = (dir: string, name: string) => join(laptop.spacePath, dir, name);
    for (const dir of dirs) {
      mkdirSync(join(laptop.spacePath, dir));
      for (const name of ["edited.txt", "deleted.txt"]) writeFileSync(at(dir, name), "before\n");
    }
    await machineUp(w);
    await laptopPresent(w);
    for (const dir of dirs) await sameUnder(w, dir);
    const t = new Terminal(laptop, gate.binaries!.lunafold, "t2-terminal");
    try {
      const [sid, waits] = await step("three replies run on the laptop, one of them in a terminal", "agents.md §4.1 hooks; router prompt delivery", async () => {
        await t.start();
        await t.turn("build it", "working on it", false);
        await waitFor("the hub has the terminal's conversation: the machine can go on with it without the laptop", async (seen) => {
          const ss = await phone.session(t.sid) as { stateSync?: string };
          seen.value = ss;
          return ss.stateSync !== undefined && ss.stateSync !== "metadata" ? true : undefined;
        }, { timeoutMs: SYNC_MS });
        const requests = [];
        for (const dir of fromPhone) requests.push(await phone.createSession(w.s.space.spaceId, "fake:write first.txt first\nfake:sleep 25000\nfake:write late.txt late\nfake:sleep 120000", dir));
        for (const dir of fromPhone) {
          await waitFor(`the reply in ${dir} wrote its first file`, () => (existsSync(at(dir, "first.txt")) ? true : undefined), { timeoutMs: 60_000, intervalMs: 50 });
          await sameUnder(w, dir);
        }
        return Promise.all(requests.map(async (r) => (await phone.sessionRequest(r.requestId)).sessionId!));
      }) as [string, string];
      await step("the network goes, each writes one more file, and the leases run out", "modes.md §5.5 (self-fence); test hook network", async () => {
        await laptop.control.network(false);
        for (const dir of fromPhone) expect(existsSync(at(dir, "late.txt")), "the late file comes after the cut").toBe(false);
        await sleep(1000);
        writeFileSync(at("t2-terminal", "late.txt"), "late");
        await waitFor("the laptop stopped its agent", () => (agentsOf(laptop.daemon).length === 0 ? true : undefined), { timeoutMs: 90_000 });
        await sleep(8000); // a terminal's reply that nobody can interrupt counts as over acpCancelWaitMs later
      });
      await step("a person goes on by hand and continues two of the sessions on the machine", "handoff.md §4; modes.md §4.1 (run-on, D-452)", async () => {
        for (const dir of dirs) {
          expect(readFileSync(at(dir, "late.txt"), "utf8")).toBe("late");
          for (const name of ["edited.txt", "new.txt"]) writeFileSync(at(dir, name), "by hand\n");
          rmSync(at(dir, "deleted.txt"));
        }
        for (const id of [sid, t.sid]) await continueOnMachine(phone, id, w.machineId, EXPIRY_MS);
        for (const id of [sid, t.sid]) await settled(w, id, "cloud", HANDOFF_MS);
        const left = await summary(w, waits);
        expect([left.state, left.pausedReason, left.where], "the third one waits for the laptop").toEqual(["paused", "laptop_away", "laptop"]);
      });
      await step("back online: the person's changes are everywhere, each late file of the two is one conflict copy", "state.md §8.2 (D-407, D-408)", async () => {
        await laptop.control.network(true);
        await laptop.waitConnected();
        for (const dir of ["t2-terminal", "t2-phone"]) {
          await waitFor(`the laptop names the late file of ${dir}`, async (seen) => {
            seen.value = (await warnings(w)).filter((x) => x.code === "lease_lost_edits");
            return (seen.value as { details?: { cwd?: string } }[]).find((x) => x.details?.cwd === dir);
          }, { timeoutMs: SYNC_MS });
          const files = await waitFor(`${dir}: the person's changes`, async () => {
            const f = await sameUnder(w, dir);
            return f.has(`${dir}/new.txt`) && !f.has(`${dir}/deleted.txt`) ? f : undefined;
          }, { timeoutMs: SYNC_MS });
          const copies = [...files.keys()].filter((p) => CONFLICT_COPY.test(p));
          expect(copies.map((p) => [p.startsWith(`${dir}/late (`), files.get(p)]), JSON.stringify([...files.keys()])).toEqual([[true, sha256("late")]]);
          expect([...files.keys()].filter((p) => !copies.includes(p)).sort()).toEqual([`${dir}/edited.txt`, ...(dir === "t2-phone" ? [`${dir}/first.txt`] : []), `${dir}/new.txt`]);
          expect(files.get(`${dir}/edited.txt`)).toBe(sha256("by hand\n"));
        }
      });
      await step("the third one goes on on the laptop, and its late file is a file like any other", "modes.md §1, §5.5 (D-450)", async () => {
        await settled(w, waits, "laptop");
        const files = await waitFor("its files are everywhere", async () => {
          const f = await sameUnder(w, "t2-waits");
          return f.has("t2-waits/late.txt") && f.has("t2-waits/new.txt") && !f.has("t2-waits/deleted.txt") ? f : undefined;
        }, { timeoutMs: SYNC_MS });
        expect([...files].sort()).toEqual([["edited", "by hand\n"], ["first", "first"], ["late", "late"], ["new", "by hand\n"]].map(([name, text]) => [`t2-waits/${name}.txt`, sha256(text!)]));
        const told = (await warnings(w)).filter((x) => x.code === "lease_lost_edits") as { details?: { cwd?: string } }[];
        expect(told.filter((x) => x.details?.cwd === "t2-waits"), "and no warning").toEqual([]);
      });
    } finally {
      t.close();
      await laptop.control.network(true);
    }
  });

  it("T3 a terminal session after one sleep, then power loss mid-turn: after one Continue the machine goes on with every turn", async () => {
    const bin = gate.binaries;
    if (bin === null) throw new Error("no binaries");
    const w = await makeWorld(stack());
    const { laptop, phone } = w;
    await machineUp(w);
    await laptopPresent(w);
    const t = new Terminal(laptop, bin.lunafold);
    const first = `first turn ${randomUUID().slice(0, 8)}`;
    const second = `second turn ${randomUUID().slice(0, 8)}`;
    const replies = async () => agentText(await phone.allEvents(t.sid));

    try {
      const e1 = await step("a plain claude starts in the synced folder and runs a first turn", "agents.md §4.1 hooks (tui_started, tui_prompt); state.md §13 transcript upload", async () => {
        await t.start();
        await t.turn("build it", `built: ${first}`, true);
        await waitFor("the first turn's reply reached the router", async () => ((await replies()).includes(first) ? true : undefined), { timeoutMs: SYNC_MS });
        return waitFor("the laptop holds the session in its terminal, idle", async (seen) => {
          const ss = await summary(w, t.sid);
          seen.value = ss;
          return ss.state === "idle" && ss.lease?.holderDeviceId === w.laptopId ? ss.epoch : undefined;
        }, { timeoutMs: 30_000 });
      });

      await step("the lid closes with the session idle, then opens", "handoff.md §3 (release flush, lease.release); test hook power", async () => {
        await laptop.control.power("will_sleep");
        await waitFor("the laptop gave the lease back", async (seen) => {
          const ss = await summary(w, t.sid);
          seen.value = ss;
          return ss.lease === null || ss.lease === undefined ? true : undefined;
        }, { timeoutMs: 60_000 });
        await laptop.control.power("did_wake");
        await laptop.waitConnected();
        await laptopPresent(w);
      });

      const e2 = await step("the next prompt in the same terminal runs under a new lease; proven point: its lines are in the router while it runs", "modes.md §6 (lease.request reply, no lease.granted); handoff.md §2.2, D-146", async () => {
        await t.turn("test it", `tested: ${second}`, false);
        const epoch = await waitFor("the terminal turn runs under a new lease", async (seen) => {
          const ss = await summary(w, t.sid);
          seen.value = ss;
          return ss.state === "running" && ss.lease?.holderDeviceId === w.laptopId && ss.epoch > e1 ? ss.epoch : undefined;
        }, { timeoutMs: 30_000 });
        await waitFor("the second turn's reply reached the router while its lease is held (before D-146: only when the lease was given back)", async (seen) => {
          const ss = await summary(w, t.sid);
          seen.value = { state: ss.state, lease: ss.lease };
          return (await replies()).includes(second) ? true : undefined;
        }, { timeoutMs: 45_000 });
        const ss = await summary(w, t.sid);
        expect([ss.lease?.holderDeviceId, ss.epoch], "the laptop still holds the lease of the second turn: no release flush brought the lines").toEqual([w.laptopId, epoch]);
        return epoch;
      });

      await step("power loss in the middle of the second turn", "chaos-power: SIGKILL to the laptop's processes", async () => {
        await killLaptop(laptop);
        t.close();
      });

      await step("the session waits for the laptop; after one Continue the machine goes on, and its conversation holds both terminal turns", "modes.md §4.1 (run-on, D-452), §5 (lease expiry, continuation); handoff.md §2.2 A2, A3", async () => {
        await continueOnMachine(phone, t.sid, w.machineId);
        await waitFor("the session continued on the machine", async (seen) => {
          const ss = await summary(w, t.sid);
          seen.value = ss;
          if (ss.state === "error") throw new Error(`the session is in error: ${JSON.stringify(ss)}`);
          return ss.epoch > e2 && ss.lastHolderDeviceId === w.machineId && ss.where === "cloud" && ss.state === "idle" ? true : undefined;
        }, { timeoutMs: EXPIRY_MS + HANDOFF_MS, intervalMs: 500 });
        const mt = findTranscript(w.runner.claudeConfigDir, t.sid);
        expect(mt, "the machine has the session's transcript").not.toBeNull();
        const text = readFileSync(mt as string, "utf8");
        expect(text.includes(first), "the machine's transcript holds the first terminal turn").toBe(true);
        expect(text.includes(second), "the machine's transcript holds the second terminal turn, the one after the sleep").toBe(true);
      });
    } finally {
      t.close();
    }
  });
});
