// Links in rendered markdown (auth.md §9): only https:, http:, mailto: and in-app routes.

export type SafeLink = { href: string; external: boolean } | null;

export function safeLink(raw: string): SafeLink {
  const href = raw.trim();
  if (href.startsWith("#/")) return { href, external: false };
  let u: URL;
  try {
    u = new URL(href);
  } catch {
    return null; // relative links and junk render as text
  }
  if (u.protocol === "https:" || u.protocol === "http:" || u.protocol === "mailto:") return { href: u.href, external: true };
  return null;
}

/** Host of a URL for highlighting (elicitation and permission text never auto-open, auth.md §9). */
export function urlParts(raw: string): { before: string; host: string; after: string } | null {
  const m = /^([a-z][a-z0-9+.-]*:\/\/(?:[^@/?#\s]*@)?)([^/?#:\s]+)(.*)$/i.exec(raw);
  if (!m) return null;
  return { before: m[1]!, host: m[2]!, after: m[3]! };
}

export const URL_IN_TEXT = /\b[a-z][a-z0-9+.-]*:\/\/[^\s<>"')\]]+/gi;
