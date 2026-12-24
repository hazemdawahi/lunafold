// What the two pages of the demo, the header of site/vercel.json and the checks share. No types: the checks are plain scripts.

/** Nothing leaves the page: no connection at all, and no part of it from another address. The header adds `frame-ancestors`. */
export const POLICY =
  "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; media-src 'self' blob:; connect-src 'none'; frame-src 'self'; worker-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'";

/** The hub's address where a screen shows it. No such address exists: `.example` is kept free for this (RFC 2606). */
export const HOST = "my-workspace.example";
