// Helpers for the MUST scenarios: named steps that say what they depend on, file trees of each side, transcripts.
import { createHash } from "node:crypto";
import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import type { CanonicalEvent, Phone, SessionSummary } from "./phone.ts";
import { waitFor } from "./wait.ts";

/**
 * Runs one scenario step. A failure names the step and what it depends on (needs and components), so phase 3 knows
 * where to look.
 */
export async function step<T>(name: string, dependsOn: string, fn: () => Promise<T>): Promise<T> {
  const started = Date.now();
  try {
    const v = await fn();
    console.info(`[e2e] ✓ ${name} (${Date.now() - started} ms)`);
    return v;
  } catch (err) {
    throw new Error(`step "${name}" failed after ${Date.now() - started} ms (depends on: ${dependsOn}): ${(err as Error).message}`, { cause: err });
  }
}

/** The laptop is away and the session waits for it (modes.md §3.2, D-453); the page offers the machine (`continueOn`). */
export async function waitsForLaptop(phone: Phone, sessionId: string, machineId: string, timeoutMs = 60_000): Promise<SessionSummary & Record<string, unknown>> {
  return waitFor("the session waits for the laptop and offers the machine", async (seen) => {
    const ss = await phone.session(sessionId);
    seen.value = ss;
    return ss.state === "paused" && ss.pausedReason === "laptop_away" && ss.continueOn === machineId ? ss : undefined;
  }, { timeoutMs });
}

/** "Continue on <the machine>": the owner's one tap once the page offers it (D-450, D-452). Nothing else moves the session. */
export async function continueOnMachine(phone: Phone, sessionId: string, machineId: string, timeoutMs?: number): Promise<void> {
  await waitsForLaptop(phone, sessionId, machineId, timeoutMs);
  const res = await phone.runOn(sessionId, machineId);
  if (res.status !== 202) throw new Error(`Continue answered ${res.status} ${JSON.stringify(res.body)}`);
}

/** Names never synced or ignored by default (state.md §10.2) that may appear in a space folder. */
const IGNORED = [/^\.DS_Store$/, /^\._/, /^\.lunafold-tmp-/, /~$/, /\.sw[po]$/];

/** path → sha256 of every regular file below `root` (ignored names skipped). */
export function localTree(root: string): Map<string, string> {
  const out = new Map<string, string>();
  if (!existsSync(root)) return out;
  /** Undefined for what was renamed or deleted since its folder was read, such as a lock of git. */
  const there = <T>(look: () => T): T | undefined => {
    try {
      return look();
    } catch (e) {
      if ((e as NodeJS.ErrnoException).code === "ENOENT") return undefined;
      throw e;
    }
  };
  const walk = (dir: string): void => {
    for (const name of there(() => readdirSync(dir).sort()) ?? []) {
      if (IGNORED.some((re) => re.test(name))) continue;
      const full = join(dir, name);
      const st = there(() => statSync(full));
      if (st?.isDirectory()) walk(full);
      else if (st?.isFile()) {
        const bytes = there(() => readFileSync(full));
        if (bytes !== undefined) out.set(relative(root, full).split("\\").join("/"), sha256(bytes));
      }
    }
  };
  walk(root);
  return out;
}

/** path → sha256 of every file of a space namespace in the router (downloaded through the phone). */
export async function routerTree(phone: Phone, ns: string): Promise<Map<string, string>> {
  const out = new Map<string, string>();
  for (const path of [...(await phone.tree(ns)).keys()].sort()) out.set(path, sha256(await phone.download(ns, path)));
  return out;
}

export function sha256(b: Buffer | string): string {
  return createHash("sha256").update(b).digest("hex");
}

export function sameTree(a: Map<string, string>, b: Map<string, string>): boolean {
  return a.size === b.size && [...a].every(([k, v]) => b.get(k) === v);
}

export function treeString(t: Map<string, string>): string {
  return [...t].map(([k, v]) => `${k}:${v.slice(0, 8)}`).join(", ");
}

/** Waits until the laptop folder, the machine folder and the router hold the same files, and returns them. */
export async function waitForSameFiles(sides: { laptop: string; machine: string }, phone: Phone, ns: string, timeoutMs: number): Promise<Map<string, string>> {
  return waitFor(
    "the same files on the laptop, the machine and the router",
    async (seen) => {
      const r = await routerTree(phone, ns);
      const l = localTree(sides.laptop);
      const m = localTree(sides.machine);
      seen.value = { router: treeString(r), laptop: treeString(l), machine: treeString(m) };
      return sameTree(r, l) && sameTree(r, m) ? r : undefined;
    },
    { timeoutMs, intervalMs: 1_000 },
  );
}

/** The transcript `<configDir>/projects/<any>/<sessionId>.jsonl`, or null. */
export function findTranscript(configDir: string, sessionId: string): string | null {
  const projects = join(configDir, "projects");
  if (!existsSync(projects)) return null;
  for (const d of readdirSync(projects)) {
    const p = join(projects, d, `${sessionId}.jsonl`);
    if (existsSync(p)) return p;
  }
  return null;
}

/** Transcript records with the device's absolute paths replaced by placeholders, for comparison across devices. */
export function normalizedTranscript(path: string, replace: [string, string][]): string[] {
  const pairs = [...replace].sort((a, b) => b[0].length - a[0].length);
  return readFileSync(path, "utf8")
    .split("\n")
    .filter((l) => l.trim() !== "")
    .map((line) => {
      let s = line;
      for (const [from, to] of pairs) s = s.split(from).join(to);
      return s;
    });
}

/** Text of the agent message chunks of `events` (acp.update agent_message_chunk), in order. */
export function agentText(events: CanonicalEvent[]): string {
  return events
    .filter((e) => e.type === "acp.update")
    .map((e) => (e.data.update as { sessionUpdate?: string; content?: { type?: string; text?: string } } | undefined) ?? {})
    .filter((u) => u.sessionUpdate === "agent_message_chunk" && u.content?.type === "text")
    .map((u) => u.content?.text ?? "")
    .join("");
}

export function eventsOf(events: CanonicalEvent[], type: string): CanonicalEvent[] {
  return events.filter((e) => e.type === type);
}

/** A transcript record with a `uuid` (user and assistant records): its message text and cwd. */
export interface TranscriptRecord {
  uuid: string;
  type: string;
  /** A string message content, or the joined `text` items of an array content; null when it has none. */
  text: string | null;
  cwd: string | null;
}

export function transcriptRecords(path: string): TranscriptRecord[] {
  const out: TranscriptRecord[] = [];
  for (const line of readFileSync(path, "utf8").split("\n")) {
    if (line.trim() === "") continue;
    const r = JSON.parse(line) as { uuid?: unknown; type?: unknown; cwd?: unknown; message?: { content?: unknown } };
    if (typeof r.uuid !== "string") continue;
    out.push({ uuid: r.uuid, type: String(r.type), text: messageText(r.message?.content), cwd: typeof r.cwd === "string" ? r.cwd : null });
  }
  return out;
}

function messageText(content: unknown): string | null {
  if (typeof content === "string") return content;
  if (!Array.isArray(content)) return null;
  const texts = content.flatMap((c: unknown) => {
    const item = c as { type?: unknown; text?: unknown } | null;
    return item !== null && item.type === "text" && typeof item.text === "string" ? [item.text] : [];
  });
  return texts.length > 0 ? texts.join("") : null;
}

/**
 * What a viewer renders (stream.md §8.5): one entry per event key, at the position of the key's first insert, with the
 * latest event's content; retracted keys are gone.
 */
export function renderMap(events: CanonicalEvent[]): CanonicalEvent[] {
  const byKey = new Map<string, CanonicalEvent>();
  for (const e of events) {
    if (e.type === "retract") {
      for (const k of (e.data.eventKeys ?? []) as string[]) byKey.delete(k);
      continue;
    }
    byKey.set(e.eventKey, e); // a Map keeps the first insert's position
  }
  return [...byKey.values()];
}

/**
 * The copies of a viewer's message in the conversation, by record: how often an agent was given it. A reply that goes on with a
 * message names it too (handoff.md §11 rule 2, D-604), and so does the copy of Lunafold's own prompt for that reply, which
 * is not the message.
 */
export function messageCopies(rendered: CanonicalEvent[], promptId: string): string[] {
  const text = (blocks: unknown) => (Array.isArray(blocks) ? blocks : [blocks]).map((b) => (b as { text?: string } | null)?.text ?? "").join("");
  const lunafolds = rendered.filter((e) => e.type === "turn.started" && e.data.promptId === promptId && e.data.source === "continuation" && e.data.prompt !== null).map((e) => text(e.data.prompt));
  const copies = rendered.filter((e) => {
    const u = (e.data.update ?? {}) as { sessionUpdate?: string; content?: unknown };
    return e.type === "acp.update" && u.sessionUpdate === "user_message_chunk" && e.data.promptId === promptId && !lunafolds.includes(text(u.content));
  });
  return [...new Set(copies.map((e) => String(e.data.recordUuid)))]; // a message of two blocks is one record with two events
}

/**
 * Viewer prompts the page would show twice: a `turn.started {source: viewer}` shows the prompt, and its transcript copy
 * is hidden only when it carries the same promptId (router/web chatView). Returns the prompt texts not matched once.
 */
export function unmatchedViewerPrompts(rendered: CanonicalEvent[]): string[] {
  return rendered.flatMap((e) => {
    if (e.type !== "turn.started" || e.data.source !== "viewer" || typeof e.data.promptId !== "string") return [];
    return messageCopies(rendered, e.data.promptId).length === 1 ? [] : [`${e.data.promptId}: ${JSON.stringify(e.data.prompt)}`];
  });
}

/** The transcript records behind a session's canonical events (A2's tailer sets `data.recordUuid`), in event order. */
export function eventRecords(events: CanonicalEvent[]): { uuid: string; update: string; text: string | null }[] {
  return events.flatMap((e) => {
    const uuid = e.data.recordUuid;
    if (e.type !== "acp.update" || typeof uuid !== "string") return [];
    const u = (e.data.update ?? {}) as { sessionUpdate?: string; content?: { type?: string; text?: string } };
    const text = (u.sessionUpdate === "user_message_chunk" || u.sessionUpdate === "agent_message_chunk") && u.content?.type === "text" ? (u.content.text ?? "") : null;
    return [{ uuid, update: u.sessionUpdate ?? "", text }];
  });
}

/** state.md §15 detokenize for one device: `@@LF_SPACE:<id>@@` and `@@LF_HOME@@` to its paths (other tokens stay). */
export function detokenize(s: string, paths: { spaces: Record<string, string>; home: string }): string {
  return s.replace(/@@LF_SPACE:([^@]+)@@/g, (m, id: string) => paths.spaces[id] ?? m).split("@@LF_HOME@@").join(paths.home);
}

/** A conflict copy's name (state.md §8): `<stem> (conflict from <deviceName> <YYYY-MM-DD> <HHMMSS>)<ext>`. */
export const CONFLICT_COPY = / \(conflict from .+ \d{4}-\d{2}-\d{2} \d{6}\)/;

/** Warnings that mean something conflicted or was held on a path that should be clean (files-api.md §4). */
export const CONFLICT_WARNINGS = ["lease_lost_edits", "conflict_branch", "protected_change_pending", "unsafe_path", "duplicate_instance"];

/**
 * The clean path left nothing to resolve: no conflict copies in the router (either namespace) or in the given local
 * trees, no agent-state conflict branch, no guard in the router or held by a device, and no conflict warning. Agent
 * namespaces answer only devices, so those reads use a device token.
 */
export async function expectNothingToResolve(
  phone: Phone,
  ns: { space: string; agent: string; deviceToken: string },
  trees: Map<string, string>[],
  daemonGuards: unknown[],
): Promise<void> {
  const found: string[] = [];
  const spaceItems = (await phone.web<{ items: unknown[] }>("GET", `/v1/ns/${ns.space}/conflicts`)).body.items;
  if (spaceItems.length > 0) found.push(`${ns.space} conflicts: ${JSON.stringify(spaceItems)}`);
  const agentItems = (await phone.bearer<{ items: unknown[] }>(ns.deviceToken, "GET", `/v1/ns/${ns.agent}/conflicts`)).body.items;
  if (agentItems.length > 0) found.push(`${ns.agent} conflicts: ${JSON.stringify(agentItems)}`);
  const branches = await phone.bearer<{ entries?: { deleted?: boolean }[] }>(ns.deviceToken, "GET", `/v1/ns/${ns.agent}/entries?path=conflicts`, undefined, [404]);
  if (branches.status === 200 && (branches.body.entries ?? []).some((e) => e.deleted !== true)) found.push(`${ns.agent} has conflict branches`);
  for (const t of trees) for (const p of t.keys()) if (CONFLICT_COPY.test(p)) found.push(`conflict copy ${p}`);
  const guards = (await phone.web<{ guards: unknown[] }>("GET", "/v1/guards?state=all")).body.guards;
  if (guards.length > 0) found.push(`router guards: ${JSON.stringify(guards)}`);
  if (daemonGuards.length > 0) found.push(`laptop guards: ${JSON.stringify(daemonGuards)}`);
  const status = (await phone.status()) as { warnings?: { code: string }[]; devices?: { name?: string; runtime?: { sync?: { guards?: unknown[] } } | null }[] };
  for (const w of status.warnings ?? []) if (CONFLICT_WARNINGS.includes(w.code)) found.push(`warning ${JSON.stringify(w)}`);
  for (const d of status.devices ?? []) if ((d.runtime?.sync?.guards ?? []).length > 0) found.push(`${d.name ?? "a device"} holds guards`);
  if (found.length > 0) throw new Error(`the clean path left something to resolve:\n${found.join("\n")}`);
}
