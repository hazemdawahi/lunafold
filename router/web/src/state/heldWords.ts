import type { GuardConfirmation } from "../contract.ts";
import { plural } from "./words.ts";

// Held deletes and changes, in words.

/** "412 files were deleted on Studio MacBook": what a held change did, and who did it. */
export function heldWords(g: Pick<GuardConfirmation, "reason" | "principal" | "deleteCount" | "changeCount">): string {
  const { name, kind } = g.principal;
  const where = kind === "device" ? `on ${name}` : `by ${name}`;
  switch (g.reason) {
    case "server_threshold":
    case "client_batch_threshold":
      return `${plural(g.deleteCount, "file")} ${g.deleteCount === 1 ? "was" : "were"} deleted ${where}`;
    case "mass_change":
      return `${plural(g.changeCount ?? g.deleteCount, "file")} changed at once ${where}`;
    case "recent_other_writer":
      return `Files that another machine had just changed were ${g.deleteCount > 0 ? "deleted or " : ""}written over ${where}`;
    default:
      return `A large change ${where} waits for you`;
  }
}

export const HELD_LINE = "Your other machines keep the files as they were until you choose.";
