import { FilesScreen } from "./FilesScreen.tsx";

/** `#/deleted/<space>?prefix=`: the folder with the list of what was deleted in it open (DeletedHere.tsx). */
export function DeletedScreen({ ns, prefix }: { ns: string; prefix: string }) {
  return <FilesScreen key={`${ns}:${prefix}`} ns={ns} dir={prefix} show="deleted" />;
}
