import { FolderOpen } from "lucide-react";
import { escapeRemote } from "../../render/remoteText.tsx";
import type { Machine } from "../../state/machines.ts";
import { placeOf } from "../../state/places.ts";
import { projectName, type ProjectView } from "../../state/projects.ts";
import { Menu } from "../shared/Menu.tsx";
import { MenuRow } from "../shared/MenuRow.tsx";
import { KeepRows } from "./KeepRows.tsx";

/** What can be done with a project of a list, behind the three dots of its row and behind a right-click on it. */
export function ProjectMenu({ project, machines }: { project: ProjectView; machines: readonly Machine[] }) {
  const name = escapeRemote(projectName(project));
  return (
    <Menu label={`Actions for ${name}`} title={name} description={escapeRemote(placeOf(project, machines))} slot="project-menu">
      <KeepRows project={project} machines={machines}>
        <MenuRow icon={FolderOpen} href={project.href}>
          Open folder
        </MenuRow>
      </KeepRows>
    </Menu>
  );
}
