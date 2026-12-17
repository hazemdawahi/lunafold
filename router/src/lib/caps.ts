// Effective plan caps (config.md §4, §9): the plan's caps with the optional WebDAV PUT override.
import { DEFAULTS, capsFor, type Caps, type Plan } from "../../../contracts/ts/src/index.ts";

export interface CapsEnv {
  LUNAFOLD_PLAN: Plan;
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
export function capsOf(env: CapsEnv): Caps {
  const caps = capsFor(env.LUNAFOLD_PLAN === "free" ? "free" : "paid");
  const override = positiveInt(env.LUNAFOLD_WEBDAV_PUT_MAX_BYTES);
  const zone = zoneBodyLimit(env);
  return { ...caps, webdavPutMaxBytes: Math.min(override ?? caps.webdavPutMaxBytes, zone) };
}
