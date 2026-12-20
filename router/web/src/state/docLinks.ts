import type { Space } from "../contract.ts";
import { baseName, extOf, pathProblem } from "../files/paths.ts";

// A file the agent names in a message or a tool call, opened beside the chat (docs/LAUNCH.md item 14). The open file
// is part of the route (`?doc=<space>:<path>`), so the back button closes it and a reload keeps it.

export interface DocRef {
  /** Space namespace (`spc_…`). */
  ns: string;
  /** Path inside the space. */
  path: string;
}

/** Where a relative path starts: the session's space and folder, or an open document's folder. */
export interface DocBase {
  spaceId: string;
  dir: string;
}

const SPACE_TOKEN = /^@@LF_SPACE:(spc_[0-9a-z]{26})@@\/(.+)$/;
const SCHEME = /^[a-z][a-z0-9+.-]*:/i;

/** Joins and resolves `.` and `..`; null when the path leaves the space. */
function resolve(dir: string, rel: string): string | null {
  const out: string[] = [];
  for (const seg of [...dir.split("/"), ...rel.split("/")]) {
    if (seg === "" || seg === ".") continue;
    if (seg === "..") {
      if (out.length === 0) return null;
      out.pop();
    } else out.push(seg);
  }
  return out.join("/");
}

function ref(ns: string, dir: string, rel: string): DocRef | null {
  const path = resolve(dir, rel);
  return path !== null && pathProblem(path) === null ? { ns, path } : null;
}

/**
 * The file a link target or a tool location names, or null when it is not a file in a space. Three forms name one:
 * a path token (`@@LF_SPACE:<id>@@/docs/plan.md`, state.md §15), the same token as the chat shows it (`<space
 * name>/docs/plan.md`, render/tokens.ts), and a path relative to `base`. Web links and paths outside the spaces
 * (`/etc/hosts`, `~/notes.md`) name none.
 */
export function docRefOf(target: string, base: DocBase | null, spaces: Pick<Space, "spaceId" | "name">[]): DocRef | null {
  let t = target.trim();
  if (t.startsWith("#") || t.startsWith("//")) return null;
  // A position in the file (`#L10`, `?plain=1`, `:42`) is not part of its path.
  t = t.replace(/[?#].*$/, "").replace(/:\d+(:\d+)?$/, "");
  const token = SPACE_TOKEN.exec(t);
  if (!token && (t === "" || SCHEME.test(t))) return null;
  if (token) t = token[2]!;
  try {
    t = decodeURIComponent(t);
  } catch {
    // not percent-encoded
  }
  if (token) return ref(token[1]!, "", t);
  for (const s of spaces) {
    if (s.name && t.startsWith(`${s.name}/`)) return ref(s.spaceId, "", t.slice(s.name.length + 1));
  }
  if (t.startsWith("/") || t.startsWith("~") || t.startsWith("$") || t.startsWith("@@")) return null;
  return base ? ref(base.spaceId, base.dir, t) : null;
}

/** The `doc` query value of a route. */
export function docParam(r: DocRef): string {
  return `${r.ns}:${r.path}`;
}

export function parseDocParam(value: string | null | undefined): DocRef | null {
  if (!value) return null;
  const i = value.indexOf(":");
  if (i <= 0) return null;
  const ns = value.slice(0, i);
  const path = value.slice(i + 1);
  return /^spc_[0-9a-z]{26}$/.test(ns) && pathProblem(path) === null ? { ns, path } : null;
}

/** Markdown documents open rendered. */
export function isMarkdownPath(path: string): boolean {
  const ext = extOf(baseName(path));
  return ext === "md" || ext === "markdown";
}
