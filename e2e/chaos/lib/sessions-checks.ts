// Checks and clients for the chaos-sessions scenarios: lease fencing seen in the router's events, what the agent read
// in its transcript, the context it resumed, and the page's in-browser editor (files-api.md §11.2).
import { createHash } from "node:crypto";
import { existsSync, readFileSync } from "node:fs";
import { contentIdOf, crc32, crc32Hex } from "../../../contracts/ts/src/files-service.ts";
import { idempotencyKey, type JsonResponse } from "../../src/http.ts";
import type { CanonicalEvent, Entry, Phone } from "../../src/phone.ts";
import { SESSION_COOKIE } from "../../src/phone.ts";

/** Device-emitted events (not the router's) per epoch: the devices that wrote session events under each epoch. */
export function devicesPerEpoch(events: CanonicalEvent[]): Map<number, Set<string>> {
  const out = new Map<number, Set<string>>();
  for (const e of events) {
    const dev = e.deviceId ?? null;
    if (dev === null || dev === "router" || typeof e.epoch !== "number") continue;
    const set = out.get(e.epoch) ?? new Set<string>();
    set.add(dev);
    out.set(e.epoch, set);
  }
  return out;
}

/** Epochs whose device events came from more than one device (two runners under one epoch). */
export function epochsWithTwoRunners(events: CanonicalEvent[]): string[] {
  return [...devicesPerEpoch(events)].filter(([, d]) => d.size > 1).map(([e, d]) => `epoch ${e}: ${[...d].join(", ")}`);
}

/** The router's `turn.ended {stopReason: lease_lost}` events. */
export function leaseLostEnds(events: CanonicalEvent[]): CanonicalEvent[] {
  return events.filter((e) => e.type === "turn.ended" && e.deviceId === "router" && e.data.stopReason === "lease_lost");
}

/**
 * Device events of an epoch accepted after the router ended that epoch's turn with `lease_lost` (modes.md §5.3, CR-28:
 * refused). Returns them described.
 */
export function eventsAfterLeaseLost(events: CanonicalEvent[]): string[] {
  const out: string[] = [];
  for (const lost of leaseLostEnds(events)) {
    for (const e of events) {
      if (e.seq > lost.seq && e.epoch === lost.epoch && e.deviceId !== "router") out.push(`seq ${e.seq} ${e.type} ${e.eventKey} from ${e.deviceId} epoch ${String(e.epoch)}`);
    }
  }
  return out;
}

/** A tool call of the agent and its result, from a device's transcript. */
export interface ToolRun {
  id: string;
  name: string;
  input: Record<string, unknown>;
  result: string | null;
  isError: boolean;
}

export function toolRuns(transcriptPath: string): ToolRun[] {
  const runs = new Map<string, ToolRun>();
  for (const line of readFileSync(transcriptPath, "utf8").split("\n")) {
    if (line.trim() === "") continue;
    const r = JSON.parse(line) as { type?: string; message?: { content?: unknown } };
    const content = r.message?.content;
    if (!Array.isArray(content)) continue;
    for (const c of content as Record<string, unknown>[]) {
      if (c.type === "tool_use" && typeof c.id === "string") {
        runs.set(c.id, { id: c.id, name: String(c.name), input: (c.input ?? {}) as Record<string, unknown>, result: null, isError: false });
      } else if (c.type === "tool_result" && typeof c.tool_use_id === "string") {
        const run = runs.get(c.tool_use_id);
        if (run !== undefined) {
          run.result = typeof c.content === "string" ? c.content : JSON.stringify(c.content);
          run.isError = c.is_error === true;
        }
      }
    }
  }
  return [...runs.values()];
}

/** The result of the agent's last `fake:read <rel>` (Read tool on a path ending in `/<rel>`). */
export function lastRead(transcriptPath: string, rel: string): ToolRun | undefined {
  return toolRuns(transcriptPath)
    .filter((r) => r.name === "Read" && String(r.input.file_path ?? "").endsWith(`/${rel}`))
    .at(-1);
}

/** The names the agent's last `fake:ls <rel>` listed. */
export function lastList(transcriptPath: string, rel: string): string[] | undefined {
  const run = toolRuns(transcriptPath)
    .filter((r) => r.name === "Bash" && r.input.command === `ls -1A ${rel}`)
    .at(-1);
  return run?.result === null || run === undefined ? undefined : run.result.split("\n").filter((n) => n !== "");
}

/** One message of the conversation a resumed agent works from (`fake:context`). */
export interface ContextRecord {
  uuid: string;
  type: string;
  compactSummary?: boolean;
  boundary?: boolean;
  text: string;
}

/** The chain the agent reported in its last `fake:context` message of a transcript. */
export function lastContext(transcriptPath: string): ContextRecord[] | null {
  let text: string | null = null;
  for (const line of readFileSync(transcriptPath, "utf8").split("\n")) {
    if (line.trim() === "") continue;
    const r = JSON.parse(line) as { type?: string; message?: { content?: unknown } };
    if (r.type !== "assistant" || !Array.isArray(r.message?.content)) continue;
    for (const c of r.message.content as { text?: unknown }[]) if (typeof c.text === "string" && c.text.startsWith("context ")) text = c.text;
  }
  if (text === null) return null;
  return (JSON.parse(text.slice("context ".length)) as { chain: ContextRecord[] }).chain;
}

/**
 * The conversation Claude Code would load from a transcript (what `fake:context` computes): from the last message
 * record back along `parentUuid` to a record without one (the first, or the last compact_boundary), oldest first.
 */
export function expectedContext(transcriptPath: string): ContextRecord[] {
  const byId = new Map<string, { parent: string | null; rec: ContextRecord }>();
  let leaf: string | null = null;
  for (const line of readFileSync(transcriptPath, "utf8").split("\n")) {
    if (line.trim() === "") continue;
    const r = JSON.parse(line) as { uuid?: unknown; parentUuid?: unknown; type?: unknown; subtype?: unknown; isCompactSummary?: unknown; message?: { content?: unknown } };
    if (typeof r.uuid !== "string") continue;
    leaf = r.uuid;
    const rec: ContextRecord = { uuid: r.uuid, type: String(r.type), text: contentText(r.message?.content) };
    if (r.isCompactSummary === true) rec.compactSummary = true;
    if (r.type === "system" && r.subtype === "compact_boundary") rec.boundary = true;
    byId.set(r.uuid, { parent: typeof r.parentUuid === "string" ? r.parentUuid : null, rec });
  }
  const chain: ContextRecord[] = [];
  const seen = new Set<string>();
  for (let id = leaf; id !== null && !seen.has(id); ) {
    const r = byId.get(id);
    if (r === undefined) break;
    seen.add(id);
    chain.push(r.rec);
    id = r.parent;
  }
  return chain.reverse();
}

function contentText(content: unknown): string {
  if (typeof content === "string") return content;
  if (!Array.isArray(content)) return "";
  return (content as { type?: string; text?: string; name?: string }[])
    .map((b) => (b.type === "text" ? (b.text ?? "") : b.type === "tool_use" ? `tool_use:${b.name ?? ""}` : b.type === "tool_result" ? "tool_result" : ""))
    .join("");
}

/** Short labels of a context chain for messages: `boundary`, `summary`, `<type>:<text>`. */
export function contextLabels(chain: ContextRecord[]): string[] {
  return chain.map((r) => (r.boundary === true ? "boundary" : r.compactSummary === true ? "summary" : `${r.type}:${r.text.startsWith("context ") ? "context" : r.text}`));
}

/** Transcript lines with a compact_boundary not followed by its isCompactSummary record (an open compaction). */
export function openCompaction(transcriptPath: string): boolean {
  if (!existsSync(transcriptPath)) return false;
  let open = false;
  for (const line of readFileSync(transcriptPath, "utf8").split("\n")) {
    if (line.includes('"isCompactSummary":true')) open = false;
    else if (line.includes('"compact_boundary"')) open = true;
  }
  return open;
}

/** A file the agent wrote (a Write tool call with a successful result), relative to the space root. */
export interface AgentWrite {
  rel: string;
  content: string;
}

/**
 * The agent's successful writes in a transcript's text: device paths (`<root>/…`) or tokenized ones
 * (`@@LF_SPACE:<id>@@/…`, state.md §15) made relative to the space root.
 */
export function agentWrites(transcript: string, root: string | null = null): AgentWrite[] {
  const uses = new Map<string, AgentWrite>();
  const out: AgentWrite[] = [];
  for (const line of transcript.split("\n")) {
    if (line.trim() === "") continue;
    const r = JSON.parse(line) as { message?: { content?: unknown } };
    if (!Array.isArray(r.message?.content)) continue;
    for (const c of r.message.content as Record<string, unknown>[]) {
      if (c.type === "tool_use" && c.name === "Write" && typeof c.id === "string") {
        const input = (c.input ?? {}) as { file_path?: unknown; content?: unknown };
        const p = String(input.file_path ?? "");
        const tok = /^@@LF_SPACE:[^@]+@@\/(.+)$/.exec(p);
        const rel = tok !== null ? (tok[1] as string) : root !== null && p.startsWith(`${root}/`) ? p.slice(root.length + 1) : null;
        if (rel !== null) uses.set(c.id, { rel, content: String(input.content ?? "") });
      } else if (c.type === "tool_result" && typeof c.tool_use_id === "string" && c.is_error !== true) {
        const w = uses.get(c.tool_use_id);
        if (w !== undefined) out.push(w);
      }
    }
  }
  return out;
}

/** The transcripts of the session's conflict branches (state.md §13.4), read with a device token. */
export async function branchTranscripts(phone: Phone, deviceToken: string, sid: string): Promise<{ path: string; text: string }[]> {
  const dir = `conflicts/sessions/${sid}`;
  const list = await phone.bearer<{ entries?: { path: string; kind: string; deleted?: boolean }[] }>(deviceToken, "GET", `/v1/ns/agt_claude/entries?path=${encodeURIComponent(dir)}`, undefined, [404]);
  if (list.status === 404) return [];
  const out: { path: string; text: string }[] = [];
  for (const e of list.body.entries ?? []) {
    if (e.kind !== "dir" || e.deleted === true) continue;
    const path = `${e.path}/transcript.jsonl`;
    const res = await fetch(`${phone.url}/v1/ns/agt_claude/file?path=${encodeURIComponent(path)}`, {
      headers: { authorization: `Bearer ${deviceToken}`, "user-agent": phone.userAgent },
      signal: AbortSignal.timeout(30_000),
    });
    if (res.status === 404) {
      await res.body?.cancel();
      continue;
    }
    if (res.status !== 200) throw new Error(`conflict branch ${path}: ${res.status} ${await res.text()}`);
    out.push({ path, text: await res.text() });
  }
  return out;
}

/** The contentId of a small text file (one chunk, state.md §2.3). */
export async function contentIdOfText(text: string): Promise<string> {
  const bytes = Buffer.from(text, "utf8");
  return contentIdOf(bytes.length === 0 ? [] : [{ sha256: createHash("sha256").update(bytes).digest("hex"), size: bytes.length }]);
}

/** The contentIds of every version of a path in the router's history (state.md §7.1), newest first. */
export async function historyContentIds(phone: Phone, ns: string, path: string): Promise<string[]> {
  const out: string[] = [];
  let before: number | null = null;
  for (;;) {
    const q: string = `path=${encodeURIComponent(path)}&limit=100${before === null ? "" : `&beforeSeq=${before}`}`;
    const page: { versions: { entry: { contentId?: string | null } | null }[]; nextBeforeSeq: number | null } = (
      await phone.web<{ versions: { entry: { contentId?: string | null } | null }[]; nextBeforeSeq: number | null }>("GET", `/v1/ns/${ns}/history?${q}`)
    ).body;
    for (const v of page.versions) if (typeof v.entry?.contentId === "string") out.push(v.entry.contentId);
    if (page.nextBeforeSeq === null) return out;
    before = page.nextBeforeSeq;
  }
}

// ---- The page's in-browser editor (files-api.md §11.2) ----

export interface Opened {
  text: string;
  etag: string;
}

/** Open: `GET file`; the editor's base is the ETag of that response (CR-33). */
export async function editorOpen(phone: Phone, ns: string, path: string): Promise<Opened> {
  const headers: Record<string, string> = { origin: phone.origin, "user-agent": phone.userAgent };
  if (phone.sessionCookie !== null) headers.cookie = `${SESSION_COOKIE}=${phone.sessionCookie}`;
  const res = await fetch(`${phone.url}/v1/ns/${ns}/file?path=${encodeURIComponent(path)}`, { headers, signal: AbortSignal.timeout(30_000) });
  if (res.status !== 200) throw new Error(`editor open ${path}: ${res.status} ${await res.text()}`);
  const etag = res.headers.get("etag");
  if (etag === null) throw new Error(`editor open ${path}: no ETag`);
  return { text: await res.text(), etag };
}

export interface CommitConflict {
  path: string;
  expected: unknown;
  current: Entry | null;
}

/**
 * Save: the bytes as one chunk (small text), `PUT /v1/blobs/{sha256}`, then commit one `put` with `base` (the opened
 * ETag, or `{absent: true}` for a conflict copy) and `message: "web edit"`. Returns the commit response; `409` is
 * returned, not thrown.
 */
export async function editorSave(
  phone: Phone,
  ns: string,
  path: string,
  text: string,
  base: { etag: string } | { absent: true },
  extra: { conflictOf?: string } = {},
): Promise<JsonResponse<{ seq?: number; error?: { code: string; details?: { conflicts?: CommitConflict[] } } }>> {
  const bytes = Buffer.from(text, "utf8");
  const sha = createHash("sha256").update(bytes).digest("hex");
  const chunks = bytes.length === 0 ? [] : [{ sha256: sha, size: bytes.length }];
  if (bytes.length > 0) {
    const headers: Record<string, string> = { origin: phone.origin, "user-agent": phone.userAgent, "content-type": "application/octet-stream", "lunafold-request": "1" };
    if (phone.sessionCookie !== null) headers.cookie = `${SESSION_COOKIE}=${phone.sessionCookie}`;
    const put = await fetch(`${phone.url}/v1/blobs/${sha}`, { method: "PUT", headers, body: new Uint8Array(bytes), signal: AbortSignal.timeout(30_000) });
    if (put.status !== 200 && put.status !== 201) throw new Error(`blob PUT ${sha}: ${put.status} ${await put.text()}`);
  }
  const change: Record<string, unknown> = {
    op: "put",
    path,
    base,
    kind: "file",
    size: bytes.length,
    chunks,
    crc32: crc32Hex(crc32(new Uint8Array(bytes))),
    contentId: await contentIdOf(chunks),
    exec: false,
    mtimeMs: Date.now(),
    ...extra,
  };
  return phone.web("POST", `/v1/ns/${ns}/commit`, { idempotencyKey: idempotencyKey(), changes: [change], message: "web edit" }, [409]);
}
