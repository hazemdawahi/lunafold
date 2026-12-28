import type { ComponentProps } from "react";
import { ProjectTabs } from "../projects/ProjectTabs.tsx";
import { DeletedScreen } from "./DeletedScreen.tsx";
import { FilesScreen } from "./FilesScreen.tsx";
import { LocksScreen } from "./LocksScreen.tsx";

// The folders on the page with sessions of our own: a project has two tabs there, its sessions and its files.

export const OurFilesScreen = (props: ComponentProps<typeof FilesScreen>) => <FilesScreen {...props} Tabs={ProjectTabs} />;
export const OurLocksScreen = (props: ComponentProps<typeof LocksScreen>) => <LocksScreen {...props} Tabs={ProjectTabs} />;
export const OurDeletedScreen = (props: ComponentProps<typeof DeletedScreen>) => <DeletedScreen {...props} Tabs={ProjectTabs} />;
