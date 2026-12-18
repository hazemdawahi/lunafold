import type { CanonicalEvent, EphemeralEvent } from "../../src/contract.ts";

// Canonical and ephemeral event builders (shapes from contracts/examples/stream).

export function ev(seq: number, eventKey: string, type: string, data: Record<string, unknown>, ts = 1_797_431_000_000 + seq): CanonicalEvent {
  return { seq, eventKey, type, ts, contentHash: `h${seq}`, data, deviceId: "dev_01m3f0e8y8fyaaajtar921sh8d", epoch: 4 } as unknown as CanonicalEvent;
}

export function acp(seq: number, eventKey: string, update: Record<string, unknown>, extra: Record<string, unknown> = {}): CanonicalEvent {
  return ev(seq, eventKey, "acp.update", { update, source: "transcript", promptId: null, recordUuid: null, truncated: null, ...extra });
}

export function agentChunk(seq: number, messageId: string, n: number, text: string, thought = false): CanonicalEvent {
  return acp(seq, `msg:${messageId}:${n}`, {
    sessionUpdate: thought ? "agent_thought_chunk" : "agent_message_chunk",
    content: { type: "text", text },
    messageId,
  });
}

export function userChunk(seq: number, messageId: string, text: string, promptId: string | null = null): CanonicalEvent {
  return acp(seq, `msg:${messageId}:0`, { sessionUpdate: "user_message_chunk", content: { type: "text", text }, messageId }, { promptId });
}

export function turnStarted(seq: number, turnId: string, source: string, prompt: unknown[] | null, promptId: string | null = null): CanonicalEvent {
  return ev(seq, `turn:${turnId}:start`, "turn.started", { turnId, promptId, source, ...(prompt ? { prompt } : {}) });
}

export function turnEnded(seq: number, turnId: string, stopReason = "end_turn"): CanonicalEvent {
  return ev(seq, `turn:${turnId}:end`, "turn.ended", { turnId, stopReason, error: null });
}

/** The tailer's notice for the agent's interrupt marker record (agents.md §3.3). */
export function interruptNotice(seq: number, recordUuid: string, text = "[Request interrupted by user]"): CanonicalEvent {
  return acp(seq, `sys:${recordUuid}`, { sessionUpdate: "notice", severity: "info", title: "Interrupted", description: text }, { recordUuid });
}

/** The router's `handoff` event at a grant (stream.md §8.3); one laptop and one machine. */
export function handoff(seq: number, epoch: number, from: "laptop" | "cloud" | null, to: "laptop" | "cloud", continued: boolean): CanonicalEvent {
  const device = { laptop: "dev_01m2h6rpe8nq3q1hhw4qwhkr9d", cloud: "dev_01m3f0e8y8fyaaajtar921sh8d" };
  const data = { from: from === null ? null : { deviceId: device[from], where: from }, to: { deviceId: device[to], where: to }, epoch, reason: "handoff", continued };
  return { ...ev(seq, `handoff:${epoch}`, "handoff", data), deviceId: "router", epoch } as CanonicalEvent;
}

export function eph(n: number, update: Record<string, unknown>, ts = 1_797_431_346_000): EphemeralEvent {
  return { n, ts, update } as unknown as EphemeralEvent;
}

export function chunkEph(n: number, messageId: string, text: string): EphemeralEvent {
  return eph(n, { sessionUpdate: "agent_message_chunk", content: { type: "text", text }, messageId });
}
