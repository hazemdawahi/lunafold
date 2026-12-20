import { D } from "../contract.ts";

// Path rules (state.md §5.1–§5.2): relative, `/`-separated, NFC, no empty/dot segments, no control characters.

const encoder = new TextEncoder();
const utf8Len = (s: string) => encoder.encode(s).length;
// eslint-disable-next-line no-control-regex
const CONTROL = /[\u0000-\u001f\u007f]/;

export type PathRule =
  | "empty"
  | "leading_slash"
  | "trailing_slash"
  | "empty_segment"
  | "dot_segment"
  | "control_character"
  | "backslash"
  | "segment_too_long"
  | "path_too_long"
  | "not_nfc";

/** Returns the broken rule, or null when `path` is a valid non-root path. */
export function pathProblem(path: string): PathRule | null {
  if (path === "") return "empty";
  if (path.startsWith("/")) return "leading_slash";
  if (path.endsWith("/")) return "trailing_slash";
  if (path.normalize("NFC") !== path) return "not_nfc";
  if (CONTROL.test(path)) return "control_character";
  if (path.includes("\\")) return "backslash";
  if (utf8Len(path) > D.pathMaxBytes) return "path_too_long";
  for (const seg of path.split("/")) {
    if (seg === "") return "empty_segment";
    if (seg === "." || seg === "..") return "dot_segment";
    if (utf8Len(seg) > D.segmentMaxBytes) return "segment_too_long";
  }
  return null;
}

/** A file or folder name the owner typed or picked: NFC, one segment. */
export function nameProblem(name: string): PathRule | null {
  if (name.includes("/")) return "empty_segment";
  return pathProblem(name.normalize("NFC"));
}

/**
 * The broken rule in words, for the field where the owner typed a `name` (nameProblem) or a `path` (pathProblem):
 * "Not a valid name: it cannot contain /." A name holds no slash at all, so every rule about slashes says that.
 */
export function ruleText(rule: PathRule, what: "name" | "path"): string {
  const name = what === "name";
  const why: Record<PathRule, string> = {
    empty: "it is empty",
    leading_slash: name ? "it cannot contain /" : "it cannot start with /",
    trailing_slash: name ? "it cannot contain /" : "it cannot end with /",
    empty_segment: name ? "it cannot contain /" : "it has two / in a row",
    dot_segment: name ? ". and .. cannot be names" : ". and .. cannot be folder names",
    control_character: "it cannot contain a tab, a line break or another control character",
    backslash: name ? "it cannot contain a backslash (\\)" : "folders are separated with /, not with a backslash (\\)",
    segment_too_long: name ? `it is longer than ${D.segmentMaxBytes} bytes` : `a folder name in it is longer than ${D.segmentMaxBytes} bytes`,
    path_too_long: `it is longer than ${D.pathMaxBytes} bytes`,
    not_nfc: "it has letters in a form the router does not take",
  };
  return `Not a valid ${what}: ${why[rule]}.`;
}

export function joinPath(dir: string, name: string): string {
  return dir === "" ? name : `${dir}/${name}`;
}

export function parentOf(path: string): string {
  const i = path.lastIndexOf("/");
  return i < 0 ? "" : path.slice(0, i);
}

export function baseName(path: string): string {
  const i = path.lastIndexOf("/");
  return i < 0 ? path : path.slice(i + 1);
}

/** Last extension of a name including its dot; none when the only dot is at position 0 (state.md §8). */
export function splitExt(name: string): { stem: string; ext: string } {
  const i = name.lastIndexOf(".");
  if (i <= 0) return { stem: name, ext: "" };
  return { stem: name.slice(0, i), ext: name.slice(i) };
}

export function extOf(name: string): string {
  return splitExt(name).ext.slice(1).toLowerCase();
}

/** Names the web page hides in listings (Finder litter, webdav.md §11). */
export function isHiddenLitter(name: string): boolean {
  return name === ".DS_Store" || name.startsWith("._");
}

/** Breadcrumb segments of a directory path. */
export function crumbs(dir: string): Array<{ name: string; path: string }> {
  if (dir === "") return [];
  const parts = dir.split("/");
  return parts.map((name, i) => ({ name, path: parts.slice(0, i + 1).join("/") }));
}

/** Truncates a string to `maxBytes` UTF-8 bytes on a code point boundary. */
export function cutUtf8(s: string, maxBytes: number): string {
  if (utf8Len(s) <= maxBytes) return s;
  let out = "";
  let used = 0;
  for (const ch of s) {
    const n = utf8Len(ch);
    if (used + n > maxBytes) break;
    out += ch;
    used += n;
  }
  return out;
}
