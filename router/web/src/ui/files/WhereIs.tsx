import type { ReactNode } from "react";
import type { Entry } from "../../contract.ts";
import { placeOf } from "../../files/fileWords.ts";
import { parentOf } from "../../files/paths.ts";
import { DOT, formatBytes } from "../../lib/format.ts";
import { projectAt, projectName, useProjects } from "../../state/projects.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { useSpaces } from "../hooks.ts";

/** Where a file is, by its project and the folders in it: "shop / docs". */
export function WhereIs({ ns, path }: { ns: string; path: string }) {
  const spaces = useSpaces();
  const projects = useProjects();
  const p = projectAt(ns, path, projects);
  const inside = p !== null && p.root !== "";
  const top = inside ? projectName(p) : (spaces.find((s) => s.spaceId === ns)?.name ?? "");
  const dir = parentOf(path);
  const below = inside ? dir.slice(p.root.length + 1) : dir;
  return <RemoteText className="truncate" text={placeOf(top, below.split("/"))} />;
}

/** The line under a file's name: how large it is, and where. `before` stands in front of both. */
export function FileLine({ ns, path, entry, before }: { ns: string; path: string; entry: Entry | null; before?: ReactNode }) {
  return (
    <span className="flex min-w-0 items-center">
      {before || entry?.kind === "file" ? (
        <span className="flex shrink-0 items-center whitespace-pre">
          {before}
          {entry?.kind === "file" ? formatBytes(entry.size) : null}
          {DOT}
        </span>
      ) : null}
      <WhereIs ns={ns} path={path} />
    </span>
  );
}
