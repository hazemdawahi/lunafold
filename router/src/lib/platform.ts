// Cloudflare's own limits as the errors of files-api.md §3.2. They come as plain messages, from a statement, an alarm or
// a call to an object (D-504).
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { nextUtcMidnight, now } from "./clock.ts";

/** Also what is left of this error when it kept an object from starting: a call to that object gets the message alone. */
const USED_UP = "a Cloudflare daily quota is used up";
const QUOTAS: Record<string, string> = { "rows written": "doRowsWrittenPerDay", "volume of requests": "doRequestsPerDay" };

/** The error of a full database or of a used-up free day; null for anything else. */
export function platformLimit(err: unknown): FilesError | null {
  const text = String((err as Error)?.message ?? err);
  if (/SQLITE_FULL|database or disk is full/i.test(text)) {
    return new FilesError("insufficient_storage", "the router's database is full", { limitName: "doStorage" });
  }
  const used = /exceeded allowed (.+?) in durable objects free tier/i.exec(text)?.[1]?.toLowerCase();
  if (used === undefined && !text.includes(USED_UP) && !/exceeded.*(rows|quota)|quota.*exceeded/i.test(text)) return null;
  const at = now();
  return new FilesError("platform_quota_exceeded", USED_UP, {
    quota: QUOTAS[used ?? "rows written"] ?? used!,
    resetAt: nextUtcMidnight(at),
    retryAfterMs: nextUtcMidnight(at) - at,
  });
}
