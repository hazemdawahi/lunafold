// One call of the router to AWS or Azure (power.md §8.3): a time limit, no redirect, no retry, a bounded answer, and
// an error as a PowerError in the provider's own words.
import { classifyPower, DEFAULTS, type PowerError, type ServerState, type StartKeyProvider } from "../../../../contracts/ts/src/index.ts";
import { readLimited } from "../../worker/bytes.ts";

const NAMES: Record<StartKeyProvider, string> = { aws: "AWS", azure: "Azure" };
export const OK: PowerError = { class: "ok", message: "" };

/** How a read, a start or a stop ended. */
export interface Outcome extends PowerError {
  state: ServerState;
}

export interface Reply {
  /** Class `ok` for an answer 2xx. */
  error: PowerError;
  /** The provider's own code of the error; "" when it gave none. */
  code: string;
  text: string;
}

let cloudFetch: typeof fetch | null = null;

/** Test seam: replaces the platform's fetch for these calls. Null restores it. */
export function setCloudFetch(f: typeof fetch | null): void {
  cloudFetch = f;
}

/** `words` finds the code and the message in the body of an error; `secrets` never appear in a message. */
export async function ask(provider: StartKeyProvider, url: string, init: RequestInit, words: (text: string) => [code: string, message: string], secrets: string[]): Promise<Reply> {
  const name = NAMES[provider];
  let status: number;
  let text: string;
  try {
    const signal = init.signal ?? AbortSignal.timeout(DEFAULTS.startKeyCallTimeoutMs);
    const res = await (cloudFetch ?? fetch)(url, { ...init, signal, redirect: "manual" });
    status = res.status;
    text = new TextDecoder().decode(await readLimited(res.body, DEFAULTS.powerOutputMaxBytes, "powerOutputMaxBytes"));
  } catch {
    return { error: { class: "unreachable", message: `${name} did not answer.` }, code: "", text: "" };
  }
  if (status >= 200 && status < 300) return { error: OK, code: "", text };
  const [code, message] = words(text);
  let cls = classifyPower(provider, `${code} ${message}`);
  // Busy or broken over there says nothing about the key.
  if (cls === "failed" && (status === 429 || status >= 500)) cls = "unreachable";
  return { error: { class: cls, message: plain(message || code || `${name} answered with HTTP status ${status}.`, secrets) }, code, text };
}

/** The provider's words as the owner reads them: one line, without the ids for its support, no secret, cut. */
function plain(text: string, secrets: string[] = []): string {
  let out = text.replace(/\s+/g, " ").trim().replace(/ (Encoded authorization failure message|Trace ID): .*$/, "");
  for (const s of secrets) out = out.replaceAll(s, "[redacted]");
  return Array.from(out).slice(0, DEFAULTS.powerMessageMaxChars).join("");
}

/** What several calls of one check say together: a right too many first, then a failure, then no answer. */
export function worst(errors: PowerError[]): PowerError {
  return errors.find((e) => e.class === "too_many_rights") ?? errors.find((e) => e.class !== "unreachable" && e.class !== "ok") ?? errors.find((e) => e.class !== "ok") ?? OK;
}

/** A key that may do more than start and stop its server (power.md §8.4). */
export const tooMany = (right: string): PowerError => ({ class: "too_many_rights", message: plain(`This key may do more than start and stop its server: ${right}.`) });
