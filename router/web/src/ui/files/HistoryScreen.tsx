import { FileViewer } from "./FileViewer.tsx";

/** `#/file/<space>?path=&show=versions`: the file with its versions open (Versions.tsx). */
export function HistoryScreen({ ns, path }: { ns: string; path: string }) {
  return <FileViewer ns={ns} path={path} versions />;
}
