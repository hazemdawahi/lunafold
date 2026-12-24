// The Worker's way to the one DO `Control` (config.md §4) and back from its Result-shaped RPC answers.
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { takeCalls } from "../blobs/calls.ts";
import type { FromWorker, Result } from "../control/types.ts";
import type { Env } from "../env.ts";
import { fromErrorBody } from "../lib/http.ts";
import { platformLimit } from "../lib/platform.ts";

export const control = (env: Env) => env.CONTROL.getByName("control");

export const fromWorker = (env: Env): FromWorker => ({ storage: env.LUNAFOLD_STORAGE, calls: takeCalls() });

/** A failed DO call (overload, reset, deploy) is `503 unavailable`, retryable (files-api.md §14.2). */
export function unreachable(err: unknown): FilesError {
  const limit = platformLimit(err);
  if (limit !== null) return limit;
  console.error(JSON.stringify({ level: "error", msg: "durable object call failed", error: String((err as Error)?.message ?? err) }));
  return new FilesError("unavailable", "the router's state is unreachable; try again", { retryAfterMs: 1000 });
}

export async function unwrap<T>(call: Promise<Result<T>>): Promise<T> {
  let r: Result<T>;
  try {
    r = await call;
  } catch (err) {
    throw unreachable(err);
  }
  if (r.ok) return r.value;
  throw fromErrorBody(r.error);
}
