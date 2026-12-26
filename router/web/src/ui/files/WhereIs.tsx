import type { ReactNode } from "react";
import type { DataLine, Entry } from "../../contract.ts";
import { placeOf } from "../../files/fileWords.ts";
import { parentOf } from "../../files/paths.ts";
import { DOT, formatBytes, formatStored } from "../../lib/format.ts";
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

/** The line under a file's name: how large it is, and where. `big` is its line where it is a big one, `before` stands in front. */
export function FileLine({ ns, path, entry, big = null, before }: { ns: string; path: string; entry: Entry | null; big?: DataLine | null; before?: ReactNode }) {
  const size = big?.path === path ? formatStored(big.size) : entry?.kind === "file" ? formatBytes(entry.size) : null;
  return (
    <span className="flex min-w-0 items-center">
      {before || size ? (
        <span className="flex shrink-0 items-center whitespace-pre">
          {before}
          {size}
          {DOT}
        </span>
      ) : null}
      <WhereIs ns={ns} path={path} />
    </span>
  );
}
