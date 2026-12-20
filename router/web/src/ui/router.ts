import { useEffect, useMemo, useState } from "react";

// Hash routes (`#/files/<ns>?path=…`): the SPA fallback serves index.html for every path, and hash routing keeps
// `/setup` and `/approve` (real paths) apart from in-app screens.

export interface Route {
  parts: string[];
  query: URLSearchParams;
}

export function parseHash(hash: string): Route {
  const h = hash.startsWith("#") ? hash.slice(1) : hash;
  const q = h.indexOf("?");
  const path = q >= 0 ? h.slice(0, q) : h;
  const query = new URLSearchParams(q >= 0 ? h.slice(q + 1) : "");
  const parts: string[] = [];
  for (const p of path.split("/")) {
    if (!p) continue;
    try {
      parts.push(decodeURIComponent(p));
    } catch {
      parts.push(p);
    }
  }
  return { parts, query };
}

export function href(parts: string[], query?: Record<string, string | number | undefined | null>): string {
  let s = `#/${parts.map((p) => encodeURIComponent(p)).join("/")}`;
  if (query) {
    const q = new URLSearchParams();
    for (const [k, v] of Object.entries(query)) if (v !== undefined && v !== null) q.set(k, String(v));
    const qs = q.toString();
    if (qs) s += `?${qs}`;
  }
  return s;
}

/** The same route with query parameters changed; null takes one out. */
export function hrefWith(r: Route, patch: Record<string, string | null>): string {
  const query: Record<string, string> = {};
  for (const [k, v] of r.query) query[k] = v;
  for (const [k, v] of Object.entries(patch)) {
    if (v === null) delete query[k];
    else query[k] = v;
  }
  return href(r.parts, query);
}

export function navigate(to: string, replace = false): void {
  if (replace) location.replace(to);
  else location.hash = to.startsWith("#") ? to.slice(1) : to;
}

export function useRoute(): Route {
  const [hash, setHash] = useState(() => location.hash);
  useEffect(() => {
    const on = () => setHash(location.hash);
    window.addEventListener("hashchange", on);
    // A hash change between the first render and this effect fired no listener (a deep link opened while booting).
    on();
    return () => window.removeEventListener("hashchange", on);
  }, []);
  return useMemo(() => parseHash(hash), [hash]);
}
