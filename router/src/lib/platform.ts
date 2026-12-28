// Cloudflare's own limits as the errors of files-api.md §3.2. They come as plain messages, from a statement, an alarm or
// a call to an object (D-504).
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { nextUtcMidnight, now } from "./clock.ts";

/** Also what is left of these errors when one kept an object from starting: a call to that object gets the message alone. */
const USED_UP = "a Cloudflare daily quota is used up";
const CAPPED = "the Cloudflare account reached the spending limit that its owner set";

/** The error of a full database, a used-up free day or a spending limit that is reached; null for anything else. */
export function platformLimit(err: unknown): FilesError | null {
  const text = String((err as Error)?.message ?? err);
  if (/SQLITE_FULL|database or disk is full/i.test(text)) {
    return new FilesError("insufficient_storage", "the router's database is full", { limitName: "doStorage" });
  }
  // The limit that the owner of a paid account set for himself. It ends with his billing cycle, which the router does not know.
  if (/exceeded the account's spending cap/i.test(text) || text.includes(CAPPED)) {
    return new FilesError("platform_quota_exceeded", CAPPED, { quota: "spendingCap", retryAfterMs: DEFAULTS.uploadHoldRetryMs });
  }
  const used = /exceeded allowed (.+?) in durable objects free tier/i.exec(text)?.[1]?.toLowerCase();
  if (used === undefined && !text.includes(USED_UP) && !/exceeded.*(rows|quota)|quota.*exceeded/i.test(text)) return null;
  const at = now();
  return new FilesError("platform_quota_exceeded", USED_UP, {
    // Its rows come as "rows read or written". Words that nobody knows are not shown to anybody.
    quota: used === "volume of requests" ? "doRequestsPerDay" : "doRowsWrittenPerDay",
    resetAt: nextUtcMidnight(at),
    retryAfterMs: nextUtcMidnight(at) - at,
  });
}
