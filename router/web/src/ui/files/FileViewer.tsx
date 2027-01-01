import { useCallback, useState } from "react";
import { Download, FilePen, Pencil, SquareArrowOutUpRight, Trash2, Upload } from "lucide-react";
import type { Entry } from "../../contract.ts";
import { downloadFile, downloadRefusal } from "../../files/download.ts";
import { commitOne, deleteChange } from "../../files/fileOps.ts";
import { isEditable } from "../../files/fileTypes.ts";
import { dayAndTime } from "../../files/fileWords.ts";
import { baseName, parentOf } from "../../files/paths.ts";
import { restoreDeleted } from "../../files/versions.ts";
import { formatBytes } from "../../lib/format.ts";
import { app, toast } from "../../state/app.ts";
import type { DocRef } from "../../state/docLinks.ts";
import { toastWithUndo } from "../../state/optimistic.ts";
import { useStore } from "../../state/store.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { confirm } from "../dialogs.tsx";
import { useNow } from "../hooks.ts";
import { Button, buttonClass, reportError } from "../kit.tsx";
import { QUIET } from "../projects/look.ts";
import { href, navigate, useRoute } from "../router.ts";
import { Menu } from "../shared/Menu.tsx";
import { MenuRow, MenuRule } from "../shared/MenuRow.tsx";
import { Page } from "../shared/Page.tsx";
import { SkeletonSub } from "../shared/Skeletons.tsx";
import { useLayout } from "../shell/layout.ts";
import { HEADER_ICON } from "../shell/ScreenHeader.tsx";
import { FileBody } from "./FileBody.tsx";
import { MoveSheet } from "./MoveSheet.tsx";
import { OpenInAppSheet, useReplace } from "./OpenInApp.tsx";
import { Values } from "./parts.tsx";
import { useOpenFile } from "./useOpenFile.ts";
import { onTheWay, warmEditor } from "./warm.ts";
import { FileLine } from "./WhereIs.tsx";
import { buttonVariants } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// The file's page: what is in it, and everything that can be done with it. On a phone a file opens here; from 768 px it
// opens as a document beside or over its folder (ui/shell/DocView.tsx), and "Open in Files" there leads here (`full=1`).
// What the page says about a file is in FileBody.tsx, and the document shows the same.

/** `versions` opens the page with the file's versions open (`#/file/<space>?path=&show=versions`). */
export function FileViewer({ ns, path: asked, versions = false }: { ns: string; path: string; versions?: boolean }) {
  const caps = useStore(app, (s) => s.status?.caps ?? null);
  const phone = useLayout() === "phone";
  /** Whether the page changes files: where that sleeps it shows them (contracts/launch.md). */
  const awake = useStore(app, (s) => s.status?.awake?.includes("page_files") === true);
  const now = useNow();
  const file = useOpenFile(ns, asked);
  const { path, entry: there } = file;
  const [sheet, setSheet] = useState<"open" | "move" | null>(null);
  // Asked for at any width (`full=1`): the links of this screen to other files keep it, so they lead to this screen.
  const full = useRoute().query.get("full") === "1";
  const fileHref = useCallback((p: string) => href(["file", ns], { path: p, full: full ? 1 : undefined }), [ns, full]);
  const linkTo = useCallback((ref: DocRef) => href(["file", ref.ns], { path: ref.path, full: full ? 1 : undefined }), [full]);
  const replace = useReplace(ns, there, file.opened, () => {
    file.reload();
    file.recheck();
  });
  const name = baseName(path);
  const back = href(["files", ns], { path: parentOf(path) || undefined });
  const refusal = there ? downloadRefusal(there.size, caps) : null;
  const editable = isEditable(there);

  const remove = async (e: Entry) => {
    if (!(await confirm("Delete this file?", "It stays under “Deleted here” in its folder, with all its versions, until your hub lets go of old files.", "Delete", true))) return;
    const done = await commitOne(ns, deleteChange(e), "web delete");
    if (done) toastWithUndo(`Deleted ${name}.`, () => restoreDeleted(ns, { path: e.path, deletedSeq: done.seq, deletedAt: Date.now(), deviceName: e.deviceName, lastEntry: e }));
    else toast(`Deleted ${name}.`, "success");
    navigate(back, true);
  };
  const download = () => downloadFile(ns, path, name, there!.size, caps);

  const menu = there ? (
    <Menu label="File actions" title={escapeRemote(name)}>
      <div className="px-3 pt-2 pb-3">
        <Values
          items={[
            { name: "Changed by", value: <RemoteText text={there.deviceName} /> },
            { name: "Changed", value: dayAndTime(there.committedAt, now) },
            { name: "Size", value: formatBytes(there.size) },
            { name: "Version", value: `${there.version.toLocaleString()}${there.exec ? ", can run" : ""}` },
          ]}
        />
        {refusal ? <p className={cn(QUIET, "mt-3")}>{refusal}</p> : null}
      </div>
      <MenuRule />
      {refusal ? null : (
        <MenuRow icon={Download} onClick={download}>
          Download
        </MenuRow>
      )}
      {awake ? (
        <>
          <MenuRow icon={SquareArrowOutUpRight} opens onClick={() => setSheet("open")}>
            Open in another app
          </MenuRow>
          <MenuRow icon={Upload} onClick={replace.choose}>
            Replace with a new version
          </MenuRow>
          <MenuRow icon={FilePen} opens onClick={() => setSheet("move")}>
            Rename or move
          </MenuRow>
          <MenuRow icon={Trash2} danger opens onClick={() => remove(there)}>
            Delete
          </MenuRow>
        </>
      ) : null}
    </Menu>
  ) : null;
  const edit = editable && awake ? (
    phone ? (
      <a href={href(["edit", ns], { path })} aria-label="Edit" className={cn(buttonVariants({ variant: "ghost", size: "icon-lg" }), HEADER_ICON, "shrink-0 press")} {...onTheWay(warmEditor)}>
        <Pencil aria-hidden="true" strokeWidth={1.8} />
      </a>
    ) : (
      <a href={href(["edit", ns], { path })} className={buttonClass({ variant: "outline", className: "shrink-0" })} {...onTheWay(warmEditor)}>
        <Pencil aria-hidden="true" className="size-[18px]" />
        Edit
      </a>
    )
  ) : null;
  return (
    <Page
      slot="file-screen"
      title={<RemoteText text={name} />}
      sub={file.waiting ? <SkeletonSub /> : <FileLine ns={ns} path={path} entry={there} big={file.big} />}
      backHref={back}
      actions={
        <>
          {edit}
          {!phone && there && !refusal ? (
            <Button variant="outline" className="shrink-0" onClick={() => void Promise.resolve().then(download).catch(reportError)}>
              <Download aria-hidden="true" className="size-[18px]" />
              Download
            </Button>
          ) : null}
          {menu}
        </>
      }
    >
      {replace.field}
      <FileBody
        ns={ns}
        file={file}
        linkTo={linkTo}
        versions={versions}
        // The other version's own address is no file's any more: on to the file, where the layout shows one by itself.
        onSettled={() => asked !== path && navigate(href(["file", ns], { path }), true)}
      />
      {sheet === "open" && there ? (
        <OpenInAppSheet
          ns={ns}
          entry={there}
          onClose={() => {
            setSheet(null);
            file.recheck();
          }}
        />
      ) : null}
      {sheet === "move" && there ? <MoveSheet ns={ns} entry={there} onClose={() => setSheet(null)} onMoved={(to) => navigate(fileHref(to), true)} /> : null}
    </Page>
  );
}
