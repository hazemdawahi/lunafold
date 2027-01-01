// A question to a device while somebody waits for the answer (D-853). It goes out once, on the connection that is open
// now, and never into the outbox: what nobody waits for any more must not happen later.
import type { ErrorCode } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { now } from "../lib/clock.ts";
import { ulid } from "../lib/ids.ts";
import { isRecord } from "../lib/json.ts";
import type { Hub, OutMsg } from "./hub.ts";
import { reasonOf } from "./job-signed.ts";

interface Question {
  deviceId: string;
  counts: boolean;
  /** When it ends without an answer. */
  until: number;
  answer(result: Record<string, unknown>): void;
  fail(err: FilesError): void;
}

/** The refusals that say something to whoever asked. Any other one is a device that did not answer. */
const REFUSALS: readonly unknown[] = ["forbidden", "not_found", "insufficient_storage", "invalid_request", "invalid_path", "never_synced_path", "protected_path"] satisfies ErrorCode[];

const unavailable = (): FilesError => new FilesError("unavailable", "the device does not answer");

export class Ask {
  /** By message id. In memory alone: a question ends with the request that waits for it. */
  private readonly open = new Map<string, Question>();

  constructor(
    private readonly hub: Pick<Hub, "toDevice">,
    /** Open questions for each device. */
    private readonly openMax: number,
  ) {}

  /**
   * The device's answer, or a FilesError: what the device refused, `unavailable` after `ms`, `rate_limited`. One that is
   * `urgent` (a Stop of a job, all that big files ask) goes out however many others are open, and is none of them.
   */
  async ask(deviceId: string, msg: OutMsg, ms: number, urgent = false): Promise<Record<string, unknown>> {
    const others = [...this.open.values()].filter((q) => q.counts && q.deviceId === deviceId);
    if (!urgent && others.length >= this.openMax) {
      const retryAfterMs = Math.max(1, Math.min(...others.map((q) => q.until)) - now());
      throw new FilesError("rate_limited", "too many open questions to this device", { retryAfterMs });
    }
    const id = `r${ulid()}`;
    let timer: number | null = null;
    try {
      return await new Promise((answer, fail) => {
        this.open.set(id, { deviceId, counts: !urgent, until: now() + ms, answer, fail });
        timer = setTimeout(() => fail(unavailable()), ms);
        if (!this.hub.toDevice(deviceId, { ...msg, id })) fail(unavailable());
      });
    } finally {
      clearTimeout(timer);
      this.open.delete(id);
    }
  }

  /** An `ack` of a device; true when it answered a question that is still open. */
  answered(deviceId: string, replyTo: unknown, result: unknown): boolean {
    const q = this.of(deviceId, replyTo);
    q?.answer(isRecord(result) ? result : {});
    return q !== null;
  }

  /** An `error` of a device. Its own words go nowhere: they can hold what nobody masked. */
  refused(deviceId: string, replyTo: unknown, error: { code?: unknown; details?: unknown }): boolean {
    const q = this.of(deviceId, replyTo);
    const { code } = error;
    const reason = code === "forbidden" ? reasonOf(error.details) : undefined;
    q?.fail(REFUSALS.includes(code) ? new FilesError(code as ErrorCode, "the device refused this", reason === undefined ? undefined : { reason }) : unavailable());
    return q !== null;
  }

  /** The device's connection ended, and the answers with it. */
  gone(deviceId: string): void {
    for (const q of this.open.values()) if (q.deviceId === deviceId) q.fail(unavailable());
  }

  private of(deviceId: string, replyTo: unknown): Question | null {
    const q = typeof replyTo === "string" ? this.open.get(replyTo) : undefined;
    return q?.deviceId === deviceId ? q : null;
  }
}
