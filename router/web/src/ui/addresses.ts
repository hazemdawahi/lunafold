// The addresses of the app: hash routes (`#/files/<ns>?path=…`). The SPA fallback serves index.html for every path, and
// hash routing keeps `/setup` and `/approve` (real paths) apart from in-app screens. Reading, writing, and the one
// table of the addresses that have moved (newAddress); router.ts holds the address the page is at.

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

/** The pages of Settings by their names under `#/more/` before. */
const SETTINGS_PAGES: Record<string, string> = {
  passkeys: "passkeys",
  "web-sessions": "browsers",
  "app-passwords": "file-apps",
  opened: "file-apps",
};

/**
 * Where an address of an earlier version is now; null for one that stays (contracts/DECISIONS.md D-410). router.ts puts
 * the new address in the place of the old one, so a link, a bookmark or a notification from before still opens its
 * screen, and Back does not return to the old address. The open file (`?doc=`) goes along.
 */
export function newAddress(r: Route): string | null {
  const [a, b] = r.parts;
  const doc = r.query.get("doc");
  const to = (parts: string[], query: Record<string, string | undefined> = {}) => href(parts, { ...query, doc });
  const q = (k: string) => r.query.get(k) || undefined;
  switch (a) {
    case "sessions":
      return to([]);
    case "files":
      return b ? null : to(["projects"]);
    case "history":
      if (!b) return to(["projects"]);
      return q("path") ? to(["file", b], { path: q("path"), full: "1", show: "versions" }) : to(["files", b]);
    case "conflicts":
      return to(["needs"], { show: "files" });
    case "locks":
      return b ? to(["files", b], { path: q("prefix"), show: "locks" }) : to(["projects"]);
    case "status":
      return to(["machines"]);
    case "more": {
      if (b === "devices") return to(["machines"]);
      const page = b ? SETTINGS_PAGES[b] : undefined;
      return to(page ? ["settings", page] : ["settings"]);
    }
    default:
      return null;
  }
}

/**
 * What of a route names its screen: the parts and the folder or file it shows. The rest (an open file, a list shown
 * open, the wide file page) changes what is on the screen, not which screen it is.
 */
export function screenKey(r: Route): string {
  const query: Record<string, string> = {};
  for (const k of ["path", "prefix", "root", "id"]) {
    const v = r.query.get(k);
    if (v) query[k] = v;
  }
  return href(r.parts, query);
}
