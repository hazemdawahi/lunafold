import { parentOf } from "../../files/paths.ts";
import { projectByAddress, type ProjectView } from "../../state/projects.ts";
import { href, parseHash, type Route } from "../addresses.ts";

// Without sessions of our own a project has one page, its folder: `#/p/<project>` and `#/files/<space>?path=<its folder>` are
// the same screen, and a file that is opened from it finds it as it was.

/** The folder that a project's address shows; any other route, and a project that nobody knows, as it is. */
export function folderRoute(r: Route, projects: readonly ProjectView[]): Route {
  if (r.parts[0] !== "p" || !r.parts[1]) return r;
  const p = projectByAddress(r.parts[1], r.query.get("root") ?? "", projects);
  return p ? parseHash(href(["files", p.spaceId], { path: p.root || undefined })) : r;
}

/** The screen that a route has behind it from 768 px, where a file opens beside its folder or over it (ShellParts.tsx). */
export function behindFile(r: Route): Route {
  const path = r.query.get("path");
  if (r.parts[0] !== "file" || !r.parts[1] || !path || r.query.get("full") === "1") return r;
  return parseHash(href(["files", r.parts[1]], { path: parentOf(path) || undefined }));
}
