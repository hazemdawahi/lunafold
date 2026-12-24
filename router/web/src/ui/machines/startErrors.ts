import type { ErrorBody } from "../../contract.ts";
import { describeError } from "../../api/errors.ts";

// Why a server did not start, in words (the machine's `lastError`, contracts/files-api.md §3.2). What the hub says with
// the code is for its log.

const WORDS: Record<string, string> = {
  machine_insufficient_capacity: "Its provider has no room for it right now.",
  machine_start_timeout: "It did not answer in time.",
  machine_crashed: "It stopped right after it started.",
  machine_not_found: "Its provider does not know it any more.",
  provider_auth_failed: "Its provider refused your hub's key.",
  provider_unavailable: "Its provider cannot be reached.",
  provider_rate_limited: "Its provider asks your hub to wait.",
  provider_error: "Its provider gave an answer that your hub does not know.",
};

/** A whole sentence: the page says more after it. */
export function startErrorWords(e: ErrorBody): string {
  const text = WORDS[e.code] ?? describeError(e);
  return /[.!?…]$/.test(text) ? text : `${text}.`;
}
