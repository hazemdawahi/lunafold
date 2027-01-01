// The texts that a computer and the machine that it commands sign (jobs.md §15), as the hub sees them. It checks no signature,
// so the ones here are none.
import type { Signed } from "../../../contracts/ts/src/index.ts";
import { base64url, randomBytes } from "../../src/lib/crypto.ts";
import type { Json } from "./client.ts";

const NONE = base64url(new Uint8Array(64).fill(7));
export const signed = (by: string, text: Json, list = 1): Signed => ({ format: 1, key: 0, by, list, with: "day", text: JSON.stringify(text), sig: NONE });

/** A new number of a question: 16 random bytes. */
export const newAsk = (): string => base64url(randomBytes(16));

/** The body of a start or a stop of `by`: `text` without the fields that every one has. */
export const order = (by: string, to: string, job: string, at: number, text: Json = {}, ask = newAsk()): { signed: Signed; ask: string } => ({
  signed: signed(by, { job, to, ...text, at, until: at + 300_000 }),
  ask,
});

/** What a device puts into its ack: its signed answer to the question that it got. */
export const answer = (by: string, asked: Json, of: "start" | "stop" | "read", at: number, result: Json): { answer: Signed } => ({
  answer: signed(by, { ask: asked["ask"], of, job: asked["jobId"], at, result }),
});

/** What the text of a signed answer says. */
export const said = (body: Json): Json => JSON.parse(body["answer"].text) as Json;
