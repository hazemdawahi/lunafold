// What a computer and the machine that it commands signed for each other (contracts/jobs.md §15), as the hub handles it. It reads
// a text for its own work and passes it on as it came. It checks no signature: that would prove nothing to anybody.
import type { Signed } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { isRecord } from "../lib/json.ts";
import { bodyOf, invalid, str, type Req } from "./http.ts";

const ASK = /^[A-Za-z0-9_-]{22}$/;
/** Why a device takes nothing of what came (stream.md §13.1). No other word of it goes on. */
const REASONS: readonly unknown[] = ["unsigned", "signer", "lists", "may_not", "update"];

/** Something with a signer and a text; null for all else. Whether it is good, only a machine says. */
export const signedOf = (v: unknown): Signed | null => (isRecord(v) && typeof v["by"] === "string" && typeof v["text"] === "string" ? (v as unknown as Signed) : null);

/** What the text says; nothing when it is no JSON object. */
export function textOf(s: Signed): Record<string, unknown> {
  try {
    const v: unknown = JSON.parse(s.text);
    return isRecord(v) ? v : {};
  } catch {
    return {};
  }
}

export const askOf = (from: Record<string, unknown>): string => str(from, "ask", { pattern: ASK });

export interface Order {
  signed: Signed;
  ask: string;
  text: Record<string, unknown>;
}

/** The body of a start or a stop. What no honest computer sends is refused here: a text of somebody else, or for another address. */
export function orderOf(req: Req): Order {
  const b = bodyOf(req);
  const signed = signedOf(b["signed"]);
  if (signed === null) throw invalid("signed", "required");
  const text = textOf(signed);
  if (signed.by !== req.principal!.id) throw invalid("signed", "by");
  if (text["job"] !== req.params["jobId"]) throw invalid("signed", "job");
  if (text["to"] !== req.params["deviceId"]) throw invalid("signed", "to");
  return { signed, ask: askOf(b), text };
}

/** The machine's own answer in the `result` of its ack. */
export function answerOf(result: Record<string, unknown>): Signed {
  const answer = signedOf(result["answer"]);
  if (answer === null) throw new FilesError("unavailable", "the device does not answer");
  return answer;
}

/** The reason of a device that refused, when it is one of those that the contract names. */
export const reasonOf = (details: unknown): string | undefined => {
  const reason = isRecord(details) ? details["reason"] : undefined;
  return REASONS.includes(reason) ? (reason as string) : undefined;
};
