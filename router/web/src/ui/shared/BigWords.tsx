import { useMemo } from "react";
import { RemoteText } from "../../render/remoteText.tsx";
import { useBigFiles } from "../../state/bigFiles.ts";
import { pickHint, workPlace, type Said } from "../../state/bigFileWords.ts";
import type { Machine } from "../../state/machines.ts";
import { projectAt, useProjects } from "../../state/projects.ts";

/** A sentence of state/bigFileWords.ts: the names in it are text from outside. `name` is a class for them. */
export function BigWords({ of, name }: { of: Said; name?: string }) {
  return (
    <>
      {of.map((p, i) => (typeof p === "string" ? <span key={i}>{p}</span> : <RemoteText key={i} text={p.name} className={name} />))}
    </>
  );
}

/** What picking a server brings along for the work in a folder, for the lists of machines; null for no folder. */
export function usePickHint(spaceId: string | null, cwd: string, machines: readonly Machine[]): (m: Machine) => Said | null {
  const view = useBigFiles(spaceId);
  const projects = useProjects();
  return useMemo(() => {
    if (!view || spaceId === null) return () => null;
    const at = workPlace(spaceId, cwd, projectAt(spaceId, cwd, projects), projects);
    return (m: Machine) => pickHint(view, at, m, machines);
  }, [view, spaceId, cwd, projects, machines]);
}
