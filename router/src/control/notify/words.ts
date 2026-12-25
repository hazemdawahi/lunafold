// What a push says (push.md §5): one of a few fixed sentences with an agent's name and a time, and a title with a
// project and a machine. Nothing that an agent, a file or a command says gets in here. contracts/schema/push.json
// lists the same sentences, so another one is a change of the contract.
import { listedAgent } from "../../../../contracts/ts/src/agent-list.ts";
import { AGENT_PROFILES } from "../../../../contracts/ts/src/agent-profiles.ts";
import { DEFAULTS } from "../../../../contracts/ts/src/index.ts";
import type { Named } from "../files/projects.ts";

export type RingKind = "permission" | "plan" | "question" | "sign_in" | "trust" | "failed" | "asleep" | "device" | "finished" | "job_ended";

/** What a sentence can name besides its kind. */
export interface Facts {
  agent?: string;
  /** permission: ACP's kind of the tool. */
  tool?: unknown;
  /** trust: a server asks for a project's values too (values.md §5.6). */
  values?: boolean;
  /** finished, job_ended: how long it ran, and whether it ended by itself. */
  ranMs?: number;
  failed?: boolean;
  /** asleep: how many replies wait, and what cannot be reached; without `lost` the computer said it falls asleep. */
  replies?: number;
  lost?: "computer" | "server";
  /** device: what asks. */
  who?: "computer" | "server";
}

// Maps, not objects: the keys come from agents, and "constructor" must not find anything.
const AGENTS = new Map(AGENT_PROFILES.map((p) => [p.kind, p.pickerName]));
const BEFORE = new Map<unknown, string>([
  ["execute", "before it runs a command"],
  ["edit", "before it changes a file"],
  ["delete", "before it changes a file"],
  ["move", "before it changes a file"],
  ["fetch", "before it opens a web page"],
]);
/** Control, bidi and zero-width characters: they could make a name read as something else. */
const HIDDEN = /[\u0000-\u001f\u007f-\u009f\u061c\u200b-\u200f\u2028-\u202e\u2060-\u2069\ufeff]/g;

/** The name of an agent for a person: one that nobody here knows goes by its kind. */
export function agentName(kind = ""): string {
  const plain = kind.replace(/[^a-z0-9]/g, "");
  const listed = listedAgent(kind);
  return AGENTS.get(kind) ?? listed?.pickerName ?? listed?.name ?? (plain.length > 1 ? plain[0]!.toUpperCase() + plain.slice(1) : "Agent");
}

/** `7 min`, `2 h`, `1 h 25 min`. */
export function duration(ms: number): string {
  const min = Math.min(Math.max(1, Math.floor(ms / 60_000)), 10_000 * 60 - 1);
  const h = Math.floor(min / 60);
  return h === 0 ? `${min} min` : min % 60 === 0 ? `${h} h` : `${h} h ${min % 60} min`;
}

export function cleanName(name: string): string {
  return Array.from(name.replace(HIDDEN, "").trim()).slice(0, DEFAULTS.pushNameMaxChars).join("");
}

/** A worktree that Claude Code made: it is named after a task, so its repository counts, or the folder it was made in. */
const OF_A_TASK = /(^|\/)\.claude\/worktrees\/.*$/;

/**
 * What the project `of` a session is called: by the name its owner gave it, else by the last part of its folder, and at
 * the root by the space's name. A session in no project but the linked folder goes by `home`, where it was started.
 */
export function project(spaceName: string, home: string, of?: Named & { main?: Named | undefined }): string {
  if (of?.kind === "workspace" && home !== "") of = undefined;
  if (of?.name === undefined && OF_A_TASK.test(of?.root ?? "")) of = of?.main ?? of;
  return of?.name ?? ((of?.root ?? home).replace(OF_A_TASK, "").split("/").pop() || spaceName);
}

/** `<project> on <machine>`, or the machine alone. */
export function titleOf(machine: string, projectName = ""): string {
  return [cleanName(projectName), cleanName(machine)].filter((x) => x !== "").join(" on ") || "Lunafold";
}

export function sentence(kind: RingKind, f: Facts): string {
  const agent = agentName(f.agent);
  const n = f.replies ?? 1;
  switch (kind) {
    case "permission":
      return `${agent} asks ${BEFORE.get(f.tool) ?? "for your permission"}.`;
    case "plan":
      return `${agent} asks about its plan.`;
    case "question":
      return `${agent} asks you a question.`;
    case "sign_in":
      return `${agent} needs you to sign in.`;
    case "trust":
      return f.values === true ? `${agent} waits for your yes.` : `${agent} waits until you trust this folder.`;
    case "failed":
      return `${agent} could not go on.`;
    case "finished":
      return `${agent} ${f.failed === true ? "stopped" : "finished"} after ${duration(f.ranMs ?? 0)}.`;
    case "job_ended":
      return `A program ${f.failed === true ? "failed" : "ended"} after ${duration(f.ranMs ?? 0)}.`;
    case "asleep":
      if (f.lost === undefined) return `The computer fell asleep in the middle of ${n === 1 ? "a reply" : `${n} replies`}.`;
      return `The ${f.lost} cannot be reached. ${n === 1 ? "A reply waits" : `${n} replies wait`} there.`;
    case "device":
      return `This ${f.who ?? "computer"} asks for your approval.`;
  }
}

export const TEST_TEXT = { title: "Lunafold", body: "Notifications work on this device." };

/** Closing quotes, brackets and Markdown marks after the question mark do not count (push.md §1). */
export const ENDS_WITH_QUESTION = /[?？؟][\s"'\p{Pe}\p{Pf}\p{Pi}*_~`]*$/u;
