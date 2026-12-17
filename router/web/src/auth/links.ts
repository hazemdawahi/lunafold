// Setup and approval links (auth.md §3, §4.1). Patterns from contracts/schema (auth.json SetupCode,
// files-api.json AdminTokenRequest).

const SETUP_CODE = /^lfs_[A-Za-z0-9_-]{43}$/;
const ADMIN_REQUEST_ID = /^atr_[0-7][0-9a-hjkmnp-tv-z]{25}$/;
const USER_CODE_CHARS = /^[A-HJ-NP-Z2-9]{8}$/;

export interface SetupLink {
  /** A well-formed code from the fragment, or null. */
  code: string | null;
  /** The fragment had a `code` that does not look like a setup code. */
  malformed: boolean;
}

/**
 * Reads `/setup#code=lfs_…` and removes the fragment with `history.replaceState` at once, before the page sends any
 * request, so the code never stays in the address bar or history (auth.md §3).
 */
export function captureSetupLink(loc: Pick<Location, "pathname" | "hash">, hist: Pick<History, "replaceState">): SetupLink | null {
  if (loc.pathname !== "/setup") return null;
  const raw = new URLSearchParams(loc.hash.startsWith("#") ? loc.hash.slice(1) : loc.hash).get("code");
  if (loc.hash) hist.replaceState(null, "", "/setup");
  if (raw === null) return { code: null, malformed: false };
  return SETUP_CODE.test(raw) ? { code: raw, malformed: false } : { code: null, malformed: true };
}

/** `/approve#atr_…` → the request id, or null when the fragment is not one. */
export function parseApproveId(hash: string): string | null {
  const id = hash.startsWith("#") ? hash.slice(1) : hash;
  return ADMIN_REQUEST_ID.test(id) ? id : null;
}

/** Normalizes what the owner typed (`abcd efgh`, `ABCDEFGH`) to `ABCD-EFGH`; null when it cannot be a user code. */
export function normalizeUserCode(input: string): string | null {
  const s = input.toUpperCase().replace(/[\s-]/g, "");
  if (!USER_CODE_CHARS.test(s)) return null;
  return `${s.slice(0, 4)}-${s.slice(4)}`;
}
