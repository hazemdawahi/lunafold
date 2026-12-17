// URL layout (webdav.md §2): `/dav` root, `/dav/<davName>/` space roots, `/dav/<davName>/<path>` entries. Request
// paths are decoded per segment (UTF-8, invalid → 400), normalized to NFC, `//` collapsed, `.`/`..` rejected and
// validated against state.md §5; hrefs are absolute paths with each segment percent-encoded.
import { validatePath } from "../../../contracts/ts/src/files-service.ts";
import { badRequest } from "./errors.ts";
import { percentEncode } from "./mime.ts";

export type DavPath =
  | { kind: "root" }
  | { kind: "space"; davName: string; path: string; trailingSlash: boolean }
  | { kind: "outside" };

export const ROOT_HREF = "/dav/";

/** The path of an absolute URL string as sent (before any dot-segment resolution), without query; `#` → 400. */
export function rawPathOf(url: string): string {
  const scheme = url.indexOf("://");
  const slash = url.indexOf("/", scheme < 0 ? 0 : scheme + 3);
  let rest = slash < 0 ? "/" : url.slice(slash);
  if (rest.includes("#")) throw badRequest("A request URI must not contain a fragment.");
  const query = rest.indexOf("?");
  if (query >= 0) rest = rest.slice(0, query);
  return rest;
}

function decodeSegment(raw: string): string {
  let segment: string;
  try {
    segment = decodeURIComponent(raw);
  } catch {
    throw badRequest("The request URI has an invalid percent-encoding.");
  }
  segment = segment.normalize("NFC");
  if (segment === "." || segment === ".." || segment.includes("/")) throw badRequest("The request URI has an invalid path segment.");
  return segment;
}

/** Maps a raw absolute path to the `/dav` layout; `400` for undecodable or invalid names. */
export function parseDavPath(rawPath: string): DavPath {
  const parts = rawPath.split("/").filter((p) => p !== "");
  if (parts[0] !== "dav") return { kind: "outside" };
  const segments = parts.slice(1).map(decodeSegment);
  if (segments.length === 0) return { kind: "root" };
  const path = segments.slice(1).join("/");
  validatePath(path, true);
  return { kind: "space", davName: segments[0]!, path, trailingSlash: rawPath.endsWith("/") };
}

/** `/dav/<davName>/<segments>`, collections with a trailing `/` (the space root always has one). */
export function hrefOf(davName: string, path: string, collection: boolean): string {
  const root = `/dav/${percentEncode(davName)}/`;
  if (path === "") return root;
  return root + path.split("/").map(percentEncode).join("/") + (collection ? "/" : "");
}

export function normalizedOrigin(origin: string): string | null {
  try {
    return new URL(origin).origin;
  } catch {
    return null;
  }
}

/**
 * Resolves a `Destination` or `If` resource tag (RFC 4918 Simple-ref: absolute URI or absolute path) against this
 * server: `foreign` when it names another origin (the request's own origin and `LUNAFOLD_ORIGIN` both count as this
 * server). `400` when unparsable.
 */
export function resolveRef(ref: string, origins: readonly string[]): DavPath | "foreign" {
  if (ref.startsWith("/")) return parseDavPath(rawPathOf(ref));
  let url: URL;
  try {
    url = new URL(ref);
  } catch {
    throw badRequest("A URI in the request is not valid.");
  }
  if (url.protocol !== "https:" && url.protocol !== "http:") return "foreign";
  if (!origins.includes(url.origin)) return "foreign";
  return parseDavPath(rawPathOf(ref));
}

export const parentOf = (path: string): string => {
  const i = path.lastIndexOf("/");
  return i < 0 ? "" : path.slice(0, i);
};
export const baseName = (path: string): string => path.slice(path.lastIndexOf("/") + 1);
export const isAncestor = (a: string, b: string): boolean => (a === "" ? b !== "" : b.startsWith(a + "/"));
export const inSubtree = (root: string, path: string): boolean => path === root || isAncestor(root, path);
export const joinPath = (dir: string, name: string): string => (dir === "" ? name : `${dir}/${name}`);
