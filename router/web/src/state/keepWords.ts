import { ApiError } from "../api/errors.ts";
import type { KeepAnswer } from "../contract.ts";
import type { Machine } from "./machines.ts";
import { OLD_COPY } from "./words.ts";

// "Keep on one computer only" in words (contracts/keep-here.md §4): what a computer answers, and why one cannot be asked.
// The names come from outside: give them as text that is safe to draw.

/** Why a computer cannot be asked now; undefined for one that can. */
export function whyNot({ device }: Pick<Machine, "device">, name: string): string | undefined {
  if (device?.presence !== "online") return "Off now";
  return device.capabilities?.includes("keep_here") ? undefined : `Update Lunafold on ${name}`;
}

/** What stands in its way. */
function reasonWords({ reason, deviceName = "another machine" }: KeepAnswer, project: string): string {
  switch (reason) {
    case "session":
      return `A session is working in ${project} on ${deviceName}. Stop it first.`;
    case "command":
      return `A command is running in ${project} on ${deviceName}. Wait for it or stop it first.`;
    case "results":
      return `Results from ${deviceName} are still on their way to ${project}. Try again when they are here.`;
    case "review":
      return `A change in ${project} waits for your yes. Answer it first.`;
    default:
      return reason ? "Not possible right now." : "";
  }
}

/** What becomes of the other copies of a project: before the tap, and after it. */
export const OTHER_COPIES = "The copies on your other machines stay there and stop syncing.";

/** The computer's own word on the click. */
export function answerWords(answer: KeepAnswer, project: string, computer: string): string {
  if (answer.state !== "kept") return reasonWords(answer, project) || `Nothing of ${project} goes up any more. The rest follows by itself.`;
  return [
    `${project} is only on ${computer} now.`,
    answer.others ? OTHER_COPIES : "",
    answer.hubCopy ? OLD_COPY : "",
  ]
    .filter(Boolean)
    .join(" ");
}

const noAnswer = (computer: string): string => `${computer} does not answer. Try again.`;

/** No answer came: the computer's silence, one that became too old meanwhile, a folder that is no whole project there, or null for what the page says of any request. */
export function failWords(e: unknown, computer: string, project: string): string | null {
  if (!(e instanceof ApiError)) return null;
  if (e.status === 503) return noAnswer(computer);
  if (e.code === "invalid_request") return `${project} is part of another project, so it cannot stay on ${computer} alone.`;
  return e.code === "not_supported" ? `Update Lunafold on ${computer}.` : null;
}
