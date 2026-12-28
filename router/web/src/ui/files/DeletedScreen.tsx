import { FilesScreen, type FolderTabs } from "./FilesScreen.tsx";

/** `#/deleted/<space>?prefix=`: the folder with the list of what was deleted in it open (DeletedHere.tsx). */
export function DeletedScreen({ ns, prefix, Tabs }: { ns: string; prefix: string; Tabs?: FolderTabs }) {
  return <FilesScreen key={`${ns}:${prefix}`} ns={ns} dir={prefix} show="deleted" Tabs={Tabs} />;
}
