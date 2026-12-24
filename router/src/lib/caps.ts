// Effective plan caps (config.md §4, §9): the plan's caps with the optional WebDAV PUT override.
import { DEFAULTS, capsFor, type Caps, type Chunk, type Plan, type StorageKind } from "../../../contracts/ts/src/index.ts";

export interface CapsEnv {
  LUNAFOLD_PLAN: Plan;
  LUNAFOLD_STORAGE?: StorageKind;
  LUNAFOLD_ZONE_BODY_LIMIT_BYTES?: string;
  LUNAFOLD_WEBDAV_PUT_MAX_BYTES?: string;
}

const positiveInt = (raw: string | undefined): number | null => {
  if (raw === undefined || !/^[1-9][0-9]{0,15}$/.test(raw.trim())) return null;
  const n = Number(raw.trim());
  return Number.isSafeInteger(n) ? n : null;
};

/** Zone request-body limit (config.md §4; default 100000000 bytes). */
export function zoneBodyLimit(env: CapsEnv): number {
  return positiveInt(env.LUNAFOLD_ZONE_BODY_LIMIT_BYTES) ?? DEFAULTS.webdavPutMaxBytes;
}

/** `LUNAFOLD_WEBDAV_PUT_MAX_BYTES` overrides `webdavPutMaxBytes` and is capped at the zone body limit. */
export function capsOf(env: CapsEnv, moving = false): Caps {
  const caps = capsFor(env.LUNAFOLD_PLAN === "free" ? "free" : "paid");
  const override = positiveInt(env.LUNAFOLD_WEBDAV_PUT_MAX_BYTES);
  const zone = zoneBodyLimit(env);
  return {
    ...caps,
    webdavPutMaxBytes: Math.min(override ?? caps.webdavPutMaxBytes, zone),
    downloadMaxChunkReads: Math.floor(caps.downloadMaxChunkReads / chunkReads([{ size: DEFAULTS.chunkMaxBytes }], env, moving)),
  };
}

/**
 * Requests that reading these chunks takes (config.md §8): one each from a bucket, one a piece from the router's own
 * storage, and both while the files move from there to a bucket.
 */
export function chunkReads(chunks: readonly Pick<Chunk, "size">[], env: Pick<CapsEnv, "LUNAFOLD_STORAGE">, moving = false): number {
  if (env.LUNAFOLD_STORAGE !== "do" && !moving) return chunks.length;
  return chunks.reduce((n, c) => n + (moving ? 1 : 0) + Math.ceil(c.size / DEFAULTS.doPieceMaxBytes), 0);
}
