import { useMemo } from "react";
import type { SessionSummary } from "../../contract.ts";
import { useBigFiles } from "../../state/bigFiles.ts";
import { sessionLine, workPlace } from "../../state/bigFileWords.ts";
import type { Machine } from "../../state/machines.ts";
import { projectOf, useProjects } from "../../state/projects.ts";
import { useHubWay } from "../hooks.ts";
import { BigWords } from "../shared/BigWords.tsx";

/**
 * The one quiet line under the head of a session while its server waits for big files of the project. It goes when they
 * are there. While the hub cannot be reached the line that says so stands in its place (shared/Lines.tsx).
 */
export function BigFilesLine({ s, server, machines }: { s: SessionSummary; server: Machine; machines: readonly Machine[] }) {
  const view = useBigFiles(s.spaceId);
  const projects = useProjects();
  const way = useHubWay();
  const line = useMemo(() => (view ? sessionLine(view, workPlace(s.spaceId, s.cwd, projectOf(s, projects), projects), server, machines) : null), [view, s, projects, server, machines]);
  if (!line || way !== "there") return null;
  // A long name gives way, and the words around it stay.
  return (
    <p data-slot="big-files-line" className="relative z-[1] flex min-h-[34px] min-w-0 shrink-0 items-center justify-center px-4 py-1.5 type-quiet whitespace-pre text-muted-foreground appear [&>span]:shrink-0">
      <BigWords of={line} name="min-w-0 truncate" />
    </p>
  );
}
