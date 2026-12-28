import { FilesScreen, type FolderTabs } from "./FilesScreen.tsx";

/** `#/files/<space>?path=&show=locks`: the folder with the list of its files in use open (InUse.tsx). */
export function LocksScreen({ ns, prefix, Tabs }: { ns: string; prefix: string; Tabs?: FolderTabs }) {
  return <FilesScreen key={`${ns}:${prefix}`} ns={ns} dir={prefix} show="locks" Tabs={Tabs} />;
}
