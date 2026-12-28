// A conversation that somebody types and closes, for a test that needs one and is not about it (typed.ts plays the agent).
// While Lunafold runs no sessions of its own it takes the place of a session from the phone: it is saved as they are, comes
// to the other computers, and goes on there.
import { existsSync, readFileSync } from "node:fs";
import type { Laptop } from "./instances.ts";
import type { Phone, SessionSummary } from "./phone.ts";
import { sessionsOn } from "./position.ts";
import { heard, open, saidIn, sessionFiles, type Kind } from "./typed.ts";
import { waitFor } from "./wait.ts";

/** Those messages, each with its reply. */
export const withReplies = (...texts: string[]): string[] => texts.flatMap((t) => [t, heard(t)]);

/** Somebody types `texts` in that folder of the linked folder, each after the reply to the last, and closes the session: a new one, or `sid`. */
export async function talks(kind: Kind, l: Laptop, folder: string, texts: string[], sid?: string): Promise<string> {
  const t = await open(kind, l, folder, sid);
  try {
    for (const text of texts) {
      const held = await t.says(text);
      if (held !== null) throw new Error(`"${text}" was held back on ${l.o.deviceName}: ${held}`);
    }
    await t.exit();
  } finally {
    t.kill();
  }
  return t.sid;
}

/** What was said in that session, as this computer has it; null without it. */
export function knownAt(kind: Kind, l: Laptop, sid: string): string[] | null {
  const file = sessionFiles(kind, l).get(sid);
  return file === undefined ? null : saidIn(readFileSync(file, "utf8"));
}

/**
 * The session is on `to` as it is on `from`, with the line that the agent writes as it closes: a copy without it is an older
 * one, and who opens that sits in an old window (D-1109). `from` has given it back: until then a message on `to` is held.
 */
export async function comesTo(phone: Phone, kind: Kind, sid: string, from: Laptop, to: Laptop, timeoutMs = 90_000): Promise<void> {
  const at = (l: Laptop): string => {
    const file = sessionFiles(kind, l).get(sid);
    const raw = file === undefined || !existsSync(file) ? "" : readFileSync(file, "utf8");
    return JSON.stringify([raw.split("\n").length, saidIn(raw)]);
  };
  await waitFor(`${to.o.deviceName} has the session ${sid} as ${from.o.deviceName}, which gave it back`, async (seen) => {
    const [here, there] = [at(from), at(to)];
    const { lease } = await sessionAt(phone, to, sid).catch(() => ({ lease: "the hub does not know it" }));
    seen.value = { here: here.slice(0, 300), there: there.slice(0, 300), lease };
    return here === there && !there.startsWith("[1,") && lease === null ? true : undefined;
  }, { timeoutMs });
}

/** The hub's entry of a session. The page reads it with sessions of our own only, a computer always. */
export const sessionAt = async (phone: Phone, l: Laptop, id: string): Promise<SessionSummary> =>
  sessionsOn ? phone.session(id) : (await phone.bearer<SessionSummary>(l.deviceToken(), "GET", `/v1/sessions/${encodeURIComponent(id)}`)).body;
