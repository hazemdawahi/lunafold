// An agent beside Claude: OpenCode, as the fake ACP agent plays it. Its stand-in is on the computer's PATH, and on the
// server it lies where Lunafold keeps its own copy, as if it had been installed there: no test downloads an agent.
import { chmodSync, existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { expect } from "vitest";
import { REPO_ROOT } from "./paths.ts";
import type { AgentStatus, CanonicalEvent, SessionSummary } from "./phone.ts";
import type { Stack } from "./stack.ts";
import { waitFor } from "./wait.ts";

export const OTHER = "opencode";
/** A device looks for a program, starts it once and says so. */
const READY_MS = 120_000;

/** What the stand-in does at its next start: it works, it needs 4 s before its first word, nobody is signed in, or it never answers. */
export type Does = "works" | "slow" | "signed-out" | "mute";

const profile = JSON.parse(readFileSync(join(REPO_ROOT, "contracts/agent-profiles", `${OTHER}.json`), "utf8")) as {
  find: { testedUpTo: string };
  install: { machine: { archives: Record<string, { sha256: string; entry: string }> } };
};

export class OtherAgent {
  private readonly s: Stack;
  private readonly file: string;
  /** Every agent of the run writes here when it works (`work`): a file outside each workspace. */
  readonly beacon: string;

  constructor(s: Stack) {
    if (s.stubs === null || s.laptop === null || s.runner === null) throw new Error("the stack has no devices");
    this.s = s;
    this.file = join(s.runDir, "stubs", `${OTHER}-does`);
    this.beacon = join(s.runDir, "beacon.log");
    this.does("works");
    this.program(s.stubs.binDir, s.laptop.o.binaries.fakeAgent, OTHER);
    const pin = profile.install.machine.archives[process.arch === "arm64" ? "arm64" : "amd64"]!;
    const copy = join(s.runner.data, "agents", OTHER);
    this.program(copy, s.laptop.o.binaries.fakeAgent, pin.entry);
    writeFileSync(join(copy, ".lunafold-install"), `archive sha256:${pin.sha256}\n`);
  }

  /** The fake agent is this build's, also on a server of an earlier release: that one's knows no agent but Claude. */
  private program(dir: string, fakeAgent: string, name: string): void {
    mkdirSync(dir, { recursive: true });
    const run = (flavor: string): string => `FAKE_ACP_PROFILE=${flavor} FAKE_ACP_VERSION=${profile.find.testedUpTo} exec '${fakeAgent}' "$@"`;
    writeFileSync(join(dir, name), [
      "#!/bin/sh",
      `# Lunafold E2E stand-in for ${OTHER} (never the real one).`,
      `does=$(cat '${this.file}')`,
      'if [ "$1" = models ]; then',
      `  [ "$does" = signed-out ] || echo acme/a-model`,
      "  exit 0",
      "fi",
      `if [ "$1" != acp ]; then ${run(OTHER)}; fi`,
      'case "$does" in',
      `  signed-out|mute) ${run("$does")} ;;`,
      "  slow) sleep 4 ;;",
      "esac",
      run(OTHER),
      "",
    ].join("\n"));
    chmodSync(join(dir, name), 0o755);
  }

  does(what: Does): void {
    writeFileSync(this.file, what);
  }

  /** The owner adds it, and the devices named say that a session can start. */
  async add(...deviceIds: string[]): Promise<void> {
    expect(await this.s.phone.addAgent(OTHER)).toContain(OTHER);
    for (const id of deviceIds) await this.on(id, (a) => a.state === "ready");
  }

  on(deviceId: string, is: (a: AgentStatus) => boolean): Promise<AgentStatus> {
    return waitFor(`${OTHER} on ${deviceId}`, async (seen) => {
      const a = await this.s.phone.agentOn(deviceId, OTHER);
      seen.value = a;
      return a !== undefined && is(a) ? a : undefined;
    }, { timeoutMs: READY_MS });
  }

  /** The chat in which `words` stand, in the agent's own store below this home folder, as `<who>: <text>`: what the agent knows. */
  chatWith(home: string, words: string): string[] {
    const dir = join(home, ".fake-agent");
    const chats = (existsSync(dir) ? readdirSync(dir) : []).filter((f) => f.endsWith(".chat")).map((f) => {
      const chat = JSON.parse(readFileSync(join(dir, f), "utf8")) as { Said: { Who: string; Text: string }[] | null };
      return (chat.Said ?? []).map((m) => `${m.Who}: ${m.Text}`);
    }).filter((said) => said.join("\n").includes(words));
    expect(chats, `the chats with "${words}"`).toHaveLength(1);
    return chats[0]!;
  }

  /** The prompt of a reply that writes `n` files, one every `ms`, and says when in the beacon. */
  work(label: string, n: number, ms: number): string {
    return `fake:work ${this.beacon} ${label} ${n} ${ms} 0`;
  }

  /** The replies that worked, in the order they began. No two of them ever at the same time: they share one folder. */
  workedAlone(): { label: string; sid: string; what: string }[] {
    if (!existsSync(this.beacon)) return [];
    const runs = new Map<string, { label: string; sid: string; what: string; from: number; to: number }>();
    for (const line of readFileSync(this.beacon, "utf8").split("\n").filter((l) => l !== "")) {
      const b = JSON.parse(line) as { t: number; run: string; sid: string; label: string; what: string };
      const run = runs.get(b.run);
      if (run === undefined) runs.set(b.run, { label: b.label, sid: b.sid, what: b.what, from: b.t, to: b.t });
      else Object.assign(run, { what: b.what, to: b.t });
    }
    const all = [...runs.values()].sort((a, b) => a.from - b.from);
    for (const [i, next] of all.entries()) {
      const before = all[i - 1];
      if (before !== undefined) expect(next.from, `${next.label} began while ${before.label} worked`).toBeGreaterThanOrEqual(before.to);
    }
    return all.map(({ label, sid, what }) => ({ label, sid, what }));
  }
}

/** The server is started, and online again under a new process. */
export async function startMachine(s: Stack): Promise<void> {
  await s.phone.machineAction("start", {}, [200, 202, 409]);
  await waitFor("the machine is online", async (seen) => {
    seen.value = (await s.phone.devices()).find((d) => d.deviceId === s.machine.device.deviceId)?.presence;
    return seen.value === "online" || undefined;
  }, { timeoutMs: 90_000 });
}

/** A new session of `agent` on a device, once its first reply is over. */
export async function sessionOf(s: Stack, agent: string, deviceId: string, prompt: string): Promise<string> {
  const { requestId } = await s.phone.createSession(s.space.spaceId, prompt, "", undefined, deviceId, agent);
  const id = await waitFor(`a session of ${agent} to start`, async (seen) => {
    const r = await s.phone.sessionRequest(requestId);
    seen.value = r;
    if (r.state === "failed" || r.state === "cancelled") throw new Error(`the session request ${r.state}: ${JSON.stringify(r.error)}`);
    return r.sessionId ?? undefined;
  }, { timeoutMs: 90_000 });
  await waitFor("its first reply to end", async () => (await s.phone.allEvents(id)).some((e) => e.type === "turn.ended") || undefined, { timeoutMs: 90_000 });
  await idle(s, id, deviceId);
  return id;
}

/** The session's place is this device, and it rests: nothing runs or waits in it. */
export function idle(s: Stack, sessionId: string, deviceId: string, timeoutMs = 90_000): Promise<SessionSummary> {
  return waitFor(`session ${sessionId} idle on ${deviceId}`, async (seen) => {
    const ss = await s.phone.session(sessionId);
    seen.value = ss;
    if (ss.state === "error") throw new Error(`session ${sessionId} is in error: ${JSON.stringify(ss)}`);
    return ss.state === "idle" && ss.where === (deviceId === s.machine.device.deviceId ? "cloud" : "laptop") && ss.queueLength === 0 && (ss.agentChange === undefined || ss.agentChange.state === "failed") ? ss : undefined;
  }, { timeoutMs, intervalMs: 250 });
}

/** The sessions of one conversation, the oldest first. Exactly one of them is current: the last (handoff.md §13). */
export async function conversation(s: Stack, sessionId: string): Promise<SessionSummary[]> {
  let first = await s.phone.session(sessionId);
  while (first.continues !== undefined) first = await s.phone.session(first.continues);
  const all: SessionSummary[] = [first];
  for (let next = first.continuedBy; next !== undefined; next = all.at(-1)!.continuedBy) {
    const ss = await s.phone.session(next);
    expect(ss.continues, `${next} goes on from the session before it`).toBe(all.at(-1)!.sessionId);
    all.push(ss);
  }
  return all;
}

/** Whose reply each of the owner's messages started, in order, over a whole conversation: `<agent>: <its last line>`. */
export async function ownersMessages(s: Stack, sessionId: string): Promise<string[]> {
  const out: string[] = [];
  for (const part of await conversation(s, sessionId)) {
    const events: CanonicalEvent[] = await s.phone.allEvents(part.sessionId);
    for (const e of events) {
      if (e.type !== "turn.started" || e.data.source !== "viewer") continue;
      const blocks = (e.data.prompt ?? []) as { text?: string }[];
      out.push(`${part.agent}: ${(blocks.at(-1)?.text ?? "").split("\n").at(-1)!}`);
    }
  }
  return out;
}
