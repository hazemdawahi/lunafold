// What the page says of a server that is not there yet, and of a session that waits to start. No first screen says it.

import type { AgentKind, MachineStatus, PausedReason } from "../contract.ts";
import { relativeTime } from "../lib/format.ts";
import { FIRST_AGENT } from "./agents.ts";
import { app } from "./app.ts";
import { type At, type Words, pausedWords } from "./words.ts";

/** Reasons whose help holds for a new session too. The others say to retry, which only a session has. */
const HELPS_A_START: readonly string[] = ["budget_exceeded", "agent_auth_missing"] satisfies PausedReason[];

/** Why a new session has not started yet, with the name of the machine it is to start on, where that is known. */
export function startWaitsWords(reason: string, at: At | null = null, agent: AgentKind = FIRST_AGENT): Words {
  const { line, help } = pausedWords(reason, at, agent);
  return { line, ...(help && HELPS_A_START.includes(reason) ? { help } : {}) };
}

/**
 * What a server on its way up says. The hub tries a start that failed again by itself: the server is still "starting" then,
 * and `retry` says when (contracts/modes.md §8).
 */
export function startingWords(s: Pick<MachineStatus, "retry" | "settingUp"> | null, now: number): string {
  if (s?.retry) return `Did not start. ${s.retry.nextAt <= now ? "Trying again now" : `Tries again ${relativeTime(s.retry.nextAt, now)}`}`;
  return s?.settingUp ? "Still setting up" : "Starting";
}

/** Why a server cannot be used yet, and the one command that helps. Setting it up again signs everything else out. */
export function notSetUpWords(provider: string): Words {
  const cost = `Every other machine${app.get().status?.awake?.includes("file_apps") ? ", browser and app password" : " and browser"} is then signed out.`;
  switch (provider) {
    case "none":
      return { line: "No server is set up. Sessions wait while your computer sleeps." };
    case "own":
      return {
        line: "Your server has not connected yet. Run the command that setup printed on it.",
        help: `When its code is used or too old, run \`npx lunafold init --recover\` on your computer for a new one. ${cost}`,
      };
    default:
      return { line: "This server cannot connect: it has no key.", help: `Run \`npx lunafold init --recover\` on your computer to give it one. ${cost}` };
  }
}
