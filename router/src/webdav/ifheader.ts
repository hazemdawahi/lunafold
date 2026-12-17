// The WebDAV `If` header (RFC 4918 §10.4; webdav.md §9): tagged or untagged lists of lock tokens and ETags with
// `Not`. Evaluated against the current state; every lock token that appears is "submitted".
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { badRequest } from "./errors.ts";

export interface IfCondition {
  not: boolean;
  /** A state token (Coded-URL content), e.g. `urn:uuid:…` or `DAV:no-lock`. */
  token?: string;
  /** An entity tag as written, e.g. `"abc"` or `W/"abc"`. */
  etag?: string;
}
export interface IfList {
  /** Resource tag (absolute URI or path), or null for untagged lists (the Request-URI). */
  resource: string | null;
  conditions: IfCondition[];
}

const malformed = () => badRequest("The If header is malformed.");
/** Each condition can cost a lookup; real clients send a handful. */
const MAX_CONDITIONS = DEFAULTS.webdavIfConditionsMax;

/** The header ended inside a list or tag. */
class Truncated extends Error {}

/**
 * Parses an `If` header value; `400` when malformed. A header cut off inside its last list (litmus formats it into a
 * 200-byte buffer, too small for Lunafold's 66-character ETags) is evaluated without that list: fewer alternatives
 * and fewer submitted tokens can only make the request fail more often, never succeed where it should not.
 */
export function parseIfHeader(value: string): IfList[] {
  const lists: IfList[] = [];
  try {
    parseLists(value, lists);
  } catch (err) {
    if (!(err instanceof Truncated)) throw err;
  }
  if (lists.length === 0) throw malformed();
  return lists;
}

function parseLists(value: string, lists: IfList[]): void {
  let i = 0;
  let tag: string | null = null;
  let tagged: boolean | null = null;
  const fail = () => (i >= value.length ? new Truncated() : malformed());
  const skip = () => {
    while (i < value.length && (value[i] === " " || value[i] === "\t")) i++;
  };
  const readUntil = (close: string) => {
    const end = value.indexOf(close, i);
    if (end < 0) throw new Truncated();
    const s = value.slice(i, end);
    i = end + 1;
    return s;
  };
  for (;;) {
    skip();
    if (i >= value.length) return;
    const c = value[i];
    if (c === "<") {
      i++;
      if (tagged === false) throw malformed();
      tagged = true;
      tag = readUntil(">").trim();
      if (tag === "") throw malformed();
      skip();
      if (value[i] !== "(") throw fail();
      continue;
    }
    if (c !== "(") throw malformed();
    i++;
    if (tagged === null) tagged = false;
    const conditions: IfCondition[] = [];
    for (;;) {
      skip();
      if (i >= value.length) throw new Truncated();
      if (value[i] === ")") {
        i++;
        break;
      }
      let not = false;
      if (value.slice(i, i + 3).toLowerCase() === "not") {
        not = true;
        i += 3;
        skip();
      }
      if (value[i] === "<") {
        i++;
        const token = readUntil(">").trim();
        if (token === "") throw malformed();
        conditions.push({ not, token });
      } else if (value[i] === "[") {
        i++;
        skip();
        const weak = value.startsWith("W/", i);
        if (weak) i += 2;
        if (value[i] !== '"') throw fail();
        i++;
        const tagValue = readUntil('"');
        skip();
        if (value[i] !== "]") throw fail();
        i++;
        conditions.push({ not, etag: `${weak ? "W/" : ""}"${tagValue}"` });
      } else {
        throw fail();
      }
    }
    if (conditions.length === 0) throw malformed();
    lists.push({ resource: tagged ? tag : null, conditions });
    if (lists.reduce((n, l) => n + l.conditions.length, 0) > MAX_CONDITIONS) throw badRequest("The If header has too many conditions.");
  }
}

/** Every lock token in the header ("submitted", RFC 4918 §10.4.1), without `DAV:no-lock`. */
export function submittedTokens(lists: readonly IfList[]): string[] {
  const tokens = new Set<string>();
  for (const list of lists) for (const c of list.conditions) if (c.token !== undefined && c.token !== "DAV:no-lock") tokens.add(c.token);
  return [...tokens];
}

/** The state of one resource as conditions see it. */
export interface ConditionState {
  /** Current entity tag; null when missing, a collection or a lock-null resource. */
  etag: string | null;
  /** Whether `token` names an active lock covering the resource, or the caller's tombstone on it (webdav.md §7.3). */
  hasToken(token: string): Promise<boolean>;
}

const opaque = (etag: string) => (etag.startsWith("W/") ? etag.slice(2) : etag);

/**
 * Evaluates the header (RFC 4918 §10.4.3): true when any list is true; a list is true when all its conditions are.
 * Returns the first true list (callers read the ETag it vouches for), or null when every list is false.
 */
export async function evaluateIf(lists: readonly IfList[], stateOf: (resource: string | null) => Promise<ConditionState>): Promise<IfList | null> {
  for (const list of lists) {
    const state = await stateOf(list.resource);
    let ok = true;
    for (const c of list.conditions) {
      let match: boolean;
      if (c.token !== undefined) match = c.token === "DAV:no-lock" ? false : await state.hasToken(c.token);
      else match = state.etag !== null && opaque(state.etag) === opaque(c.etag!);
      if (match === c.not) {
        ok = false;
        break;
      }
    }
    if (ok) return list;
  }
  return null;
}
