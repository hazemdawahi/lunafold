import type { AgentKind, CanonicalEvent, Device, PendingElicitation, PendingPermission, SessionDetail } from "../../src/contract.ts";
import type { State } from "./state.ts";

// A session of the mock hub, told as a story: what the owner asked, what the agent said and did, and what it waits for.
// The scenes (home.ts) and the long session (long.ts) are made of these. No Node here, and every machine comes from
// the state, so that a page can play the hub with the same sessions.

const SECOND = 1000;

/** What Claude offers beside a command, in its own words: the second one keeps a rule for the commands it names. */
export const commandOptions = (commands: string): PendingPermission["options"] => [
  { optionId: "allow-once", name: "Yes", kind: "allow_once" },
  { optionId: "allow-with-updates", name: `Yes, and don't ask again for ${commands} commands`, kind: "allow_always" },
  { optionId: "reject", name: "No", kind: "reject_once" },
];

const AGENT_MODES = {
  currentModeId: "default",
  availableModes: [
    { id: "default", name: "Default" },
    { id: "acceptEdits", name: "Accept Edits" },
    { id: "plan", name: "Plan Mode" },
  ],
} as unknown as NonNullable<SessionDetail["agentModes"]>;

export const COMMANDS = [
  { name: "review", description: "Review the current changes" },
  { name: "compact", description: "Make room: keep a summary of the conversation", input: { hint: "what to keep" } },
  { name: "init", description: "Write a CLAUDE.md for this project" },
] as unknown as NonNullable<SessionDetail["availableCommands"]>;

/** The models of an agent by their full names. One that is not here says nothing about its own. */
export const MODELS: Readonly<Record<string, ReadonlyArray<{ value: string; name: string; description: string }>>> = {
  claude: [
    { value: "opus", name: "Opus 5.6", description: "For hard, long work" },
    { value: "sonnet", name: "Sonnet 5.6", description: "For everyday work" },
    { value: "haiku", name: "Haiku 5.5", description: "Quick answers" },
  ],
  codex: [
    { value: "gpt-6.3-astra", name: "GPT-6.3 Astra", description: "For hard, long work" },
    { value: "gpt-6.2-sol", name: "GPT-6.2 Sol", description: "For everyday work" },
  ],
};

/** The agent's own list of its models, as a session has it (ACP, a config option of the category "model"). */
export function configOptions(agent: AgentKind = "claude", current?: string): NonNullable<SessionDetail["configOptions"]> {
  const options = MODELS[agent];
  return options ? [{ id: "model", name: "Model", category: "model", type: "select", currentValue: current ?? options[0]!.value, options: [...options] }] : [];
}

/** Every device of the state, by what it is to the owner. */
export function devicesOf(st: State): { home: Device; server: Device } {
  const home = st.devices.find((d) => d.kind === "laptop" && d.primary) ?? st.devices.find((d) => d.kind === "laptop");
  const server = st.devices.find((d) => d.deviceId === st.status.machine.deviceId) ?? st.devices.find((d) => d.kind === "machine");
  if (!home || !server) throw new Error("the mock hub has no computer or no server");
  return { home, server };
}

export interface ToolCall {
  title: string;
  kind: string;
  /** Files it touches, in the space. */
  files?: string[];
  input?: Record<string, unknown>;
  output?: string;
  diff?: { path: string; oldText: string | null; newText: string };
  /** A picture it made: the hash of its blob. */
  image?: string;
  failed?: boolean;
}

export class Story {
  readonly sessionId: string;
  readonly on: Device;
  readonly spaceId: string;
  readonly events: CanonicalEvent[] = [];
  readonly permissions: PendingPermission[] = [];
  readonly elicitations: PendingElicitation[] = [];
  turn: { turnId: string; startedAt: number; promptId: string } | null = null;
  /** When the next record is written. */
  at: number;
  private n = 0;

  /** `start` is when the owner asked first; each record comes a few seconds after the one before. */
  constructor(sessionId: string, on: Device, spaceId: string, start: number) {
    this.sessionId = sessionId;
    this.on = on;
    this.spaceId = spaceId;
    this.at = start;
  }

  private id(prefix: string): string {
    this.n += 1;
    return `${prefix}_${this.sessionId.slice(0, 8)}${String(this.n).padStart(6, "0")}`;
  }

  private add(eventKey: string, type: string, data: Record<string, unknown>): number {
    const seq = this.events.length + 1;
    this.events.push({ seq, eventKey, type, ts: this.at, contentHash: `${this.sessionId.slice(0, 8)}-${seq}`, data, deviceId: this.on.deviceId, epoch: 1 } as unknown as CanonicalEvent);
    this.at += 4 * SECOND;
    return seq;
  }

  private update(eventKey: string, update: Record<string, unknown>): void {
    this.add(eventKey, "acp.update", { update, source: "transcript", promptId: null, recordUuid: null, truncated: null });
  }

  /** The path of a file as a record has it (stream.md §8). */
  path(rel: string): string {
    return `@@LF_SPACE:${this.spaceId}@@/${rel}`;
  }

  ask(text: string, images: string[] = []): this {
    const turnId = this.id("trn");
    const promptId = this.id("prm");
    this.turn = { turnId, startedAt: this.at, promptId };
    const pictures = images.map((sha256) => ({ type: "image", mimeType: "image/png", data: "", uri: `lunafold-blob:${sha256}` }));
    this.add(`turn:${turnId}:start`, "turn.started", { turnId, promptId, source: "viewer", prompt: [...pictures, { type: "text", text }] });
    return this;
  }

  think(text: string): this {
    const messageId = this.id("msg");
    this.update(`msg:${messageId}:0`, { sessionUpdate: "agent_thought_chunk", content: { type: "text", text }, messageId });
    return this;
  }

  say(text: string): this {
    const messageId = this.id("msg");
    this.update(`msg:${messageId}:0`, { sessionUpdate: "agent_message_chunk", content: { type: "text", text }, messageId });
    return this;
  }

  /** What the machine says about itself, under a key of its own: a project that gets ready. */
  note(key: string, title: string, description: string): this {
    this.update(key, { sessionUpdate: "notice", severity: "info", title, description });
    return this;
  }

  private call(t: ToolCall): Record<string, unknown> & { toolCallId: string } {
    return {
      toolCallId: this.id("toolu"),
      title: t.title,
      kind: t.kind,
      status: "pending",
      ...(t.files ? { locations: t.files.map((f) => ({ path: this.path(f) })) } : {}),
      ...(t.input ? { rawInput: t.input } : {}),
    };
  }

  /** A tool call and its result. */
  did(t: ToolCall): this {
    const call = this.call(t);
    this.update(`tool:${call.toolCallId}`, { sessionUpdate: "tool_call", ...call });
    const content: unknown[] = [];
    if (t.output !== undefined) content.push({ type: "content", content: { type: "text", text: t.output } });
    if (t.diff) content.push({ type: "diff", path: this.path(t.diff.path), oldText: t.diff.oldText, newText: t.diff.newText });
    if (t.image) content.push({ type: "content", content: { type: "image", mimeType: "image/png", data: "", uri: `lunafold-blob:${t.image}` } });
    this.update(`tool:${call.toolCallId}:result`, { sessionUpdate: "tool_call_update", toolCallId: call.toolCallId, status: t.failed ? "failed" : "completed", content });
    return this;
  }

  /** A tool call that runs now. */
  doing(t: ToolCall): this {
    const call = this.call(t);
    this.update(`tool:${call.toolCallId}`, { sessionUpdate: "tool_call", ...call, status: "in_progress" });
    return this;
  }

  /** A tool call that waits for the owner's answer. */
  asksFor(t: ToolCall, options: PendingPermission["options"]): this {
    const call = this.call(t);
    const requestId = this.id("per");
    const requestedAt = this.at;
    this.update(`tool:${call.toolCallId}`, { sessionUpdate: "tool_call", ...call });
    const seq = this.add(`perm:${requestId}`, "permission.requested", { requestId, toolCall: call, options, source: "acp" });
    this.permissions.push({ requestId, toolCall: call as unknown as PendingPermission["toolCall"], options, requestedAt, seq });
    return this;
  }

  /** A question of Claude's as its adapter sends it: the choices, each with what it means, and the field for one's own words. */
  asksWhich(message: string, title: string, choices: Record<string, string>): this {
    const requestId = this.id("elc");
    const requestedAt = this.at;
    const requestedSchema = {
      type: "object",
      properties: {
        question_0: { type: "string", title, oneOf: Object.entries(choices).map(([name, description]) => ({ const: name, title: name, description })) },
        question_0_custom: { type: "string", title: "Other", description: "Type your own answer, or add a note to the option you chose above (optional)." },
      },
    } as unknown as PendingElicitation["requestedSchema"];
    const seq = this.add(`elic:${requestId}`, "elicitation.requested", { requestId, message, requestedSchema, toolCallId: null });
    this.elicitations.push({ requestId, message, requestedSchema, toolCallId: null, requestedAt, seq });
    return this;
  }

  end(stopReason = "end_turn"): this {
    if (this.turn) this.add(`turn:${this.turn.turnId}:end`, "turn.ended", { turnId: this.turn.turnId, stopReason, error: null });
    this.turn = null;
    return this;
  }
}

/** The session of a story: idle once its turn has ended, else working or waiting. `patch` says what else is true of it. */
export function sessionOf(story: Story, title: string, cwd: string, patch: Partial<SessionDetail> = {}): SessionDetail {
  const waits = story.permissions.length + story.elicitations.length;
  const state = patch.state ?? (waits > 0 ? "awaiting_permission" : story.turn ? "running" : "idle");
  const works = state === "running" || state === "awaiting_permission";
  const where = story.on.kind === "machine" ? "cloud" : "laptop";
  const last = story.events.at(-1)?.ts ?? story.at;
  const { deviceId } = story.on;
  return {
    sessionId: story.sessionId,
    agent: "claude",
    spaceId: story.spaceId,
    cwd,
    title,
    state,
    pausedReason: null,
    errorReason: null,
    where: works || state === "idle" ? where : "none",
    kind: works ? "acp" : null,
    runnerDeviceId: works ? deviceId : null,
    lease: works ? { sessionId: story.sessionId, holderDeviceId: deviceId, epoch: 1, kind: "acp", status: "active", grantedAt: story.turn?.startedAt ?? last, expiresAt: last + 60 * SECOND } : null,
    epoch: 1,
    lastHolderDeviceId: deviceId,
    attached: null,
    queueLength: 0,
    pendingInputs: waits,
    lastSeq: story.events.at(-1)?.seq ?? 0,
    stateSync: "full",
    stateBytes: 180_000,
    pinned: false,
    archived: false,
    createdAt: story.events[0]?.ts ?? last,
    updatedAt: last,
    lastActivityAt: last,
    createdFrom: null,
    usage: { used: 38_000 + story.events.length * 900, size: 200_000, costUsd: null },
    agentModeId: "default",
    ...(where === "cloud" && works ? { canSwitchToLaptop: true } : {}),
    canSetAgentMode: true,
    queue: [],
    permissions: story.permissions,
    elicitations: story.elicitations,
    currentTurn: works ? story.turn : null,
    agentModes: AGENT_MODES,
    availableCommands: COMMANDS,
    configOptions: configOptions(),
    ...patch,
  } as SessionDetail;
}
