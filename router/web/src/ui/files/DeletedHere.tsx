import { useEffect, useRef, useState } from "react";
import { Eraser } from "lucide-react";
import type { DeletedItem, DeletedPage } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { dayAndTime } from "../../files/fileWords.ts";
import { eraseForGood, restoreDeleted } from "../../files/versions.ts";
import { DOT } from "../../lib/format.ts";
import { app } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { useKept } from "../../state/kept.ts";
import { EMPTY } from "../../state/words.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { confirm } from "../dialogs.tsx";
import { ActionButton } from "../kit.tsx";
import { Fold } from "../projects/Fold.tsx";
import { PLAIN_BUTTON, QUIET, ROW_SIDES } from "../projects/look.ts";
import { Arriving, SkeletonFiles } from "../projects/skeletons.tsx";
import { Menu } from "../shared/Menu.tsx";
import { MenuRow } from "../shared/MenuRow.tsx";
import { Sentence } from "../shared/Lines.tsx";
import { Failed } from "../shared/Page.tsx";
import { entryIcon, ItemRow, Items } from "./parts.tsx";
import { BRING_BACK, restoredText, stillListedText } from "./restored.ts";
import { cn } from "@/lib/utils";

// What was deleted in a folder and below it, as the folder's last row (files-api.md §8.5): one tap opens the list in its
// place, a second brings something back. Erasing for good, with every version, is behind each row's dots.

/** An item's path inside the folder it is listed in. */
const inside = (dir: string, path: string) => (dir && path.startsWith(`${dir}/`) ? path.slice(dir.length + 1) : path);

async function erase(ns: string, item: DeletedItem): Promise<boolean> {
  const ok = await confirm(
    "Erase for good?",
    <>
      Every version of <RemoteText text={item.path} /> goes, from your hub and from its history. For a password that got into a file, change the password too: Cloudflare can keep a copy for 30 days. It cannot be undone.
    </>,
    "Erase forever",
    true,
  );
  if (ok) await eraseForGood(ns, [item.path]);
  return ok;
}

/**
 * `gone` changes when something went from the folder while it is on the screen: the list is read again. The row shows
 * once the hub has said that there is something in it, or when the list was asked for (`open`).
 */
export function DeletedHere({ ns, dir, now, open, onOpen, gone }: { ns: string; dir: string; now: number; open: boolean; onOpen: (open: boolean) => void; gone: number }) {
  // The first page, once for each visit of the folder: with all of them on it the row can say how many there are.
  const res = useKept<DeletedPage>(`deleted:${ns}:${dir}`, () => filesApi.deleted(ns, dir));
  const { reload, setData } = res;
  const awake = useStore(app, (s) => s.status?.awake?.includes("page_files") === true);
  const before = useRef(gone);
  useEffect(() => {
    if (before.current !== gone) reload();
    before.current = gone;
  }, [gone, reload]);

  // What the last restore brought back. Rows below a restored folder that the list still holds once it is read again
  // were deleted before the folder: the note says so, so that they do not look like a restore that failed.
  const [restored, setRestored] = useState<{ path: string; text: string } | null>(null);
  const items = res.data?.items ?? [];
  const more = res.data?.nextCursor ?? null;
  const below = restored && !res.refreshing ? items.filter((it) => it.path.startsWith(`${restored.path}/`)).length : 0;

  if (!open && items.length === 0) return null;

  const restore = async (it: DeletedItem) => {
    setRestored(null);
    const result = await restoreDeleted(ns, it);
    setRestored({ path: it.path, text: restoredText(it.path, result) });
    reload();
  };
  const loadMore = async () => {
    const page = await filesApi.deleted(ns, dir, more);
    setData({ items: [...items, ...page.items], nextCursor: page.nextCursor });
  };
  return (
    <Fold slot="deleted-here" title={`Deleted here${items.length > 0 && !more ? `${DOT}${items.length}` : ""}`} open={open} onOpen={onOpen}>
      <div className="flex flex-col gap-2 pb-2">
        {restored ? (
          <p role="status" data-slot="restored" className={cn(QUIET, ROW_SIDES, "text-foreground [overflow-wrap:anywhere]")}>
            <RemoteText text={restored.text} />
            {below ? (
              <>
                {" "}
                <RemoteText text={stillListedText(restored.path, below)} />
              </>
            ) : null}
          </p>
        ) : null}
        <Arriving waiting={!res.data && !res.error} shape={<SkeletonFiles rows={2} inList />} onAgain={reload}>
          {res.error ? (
            <Failed error={res.error} onRetry={reload} />
          ) : items.length === 0 ? (
            <p className={cn(QUIET, ROW_SIDES)}>{EMPTY.deleted}</p>
          ) : (
            <Items label="Deleted files">
              {items.map((it) => (
                <ItemRow
                  key={`${it.path}-${it.deletedSeq}`}
                  slot="deleted-item"
                  icon={entryIcon(it.lastEntry)}
                  title={<RemoteText text={inside(dir, it.path)} />}
                  meta={
                    <>
                      {it.lastEntry.kind === "dir" ? `Folder${DOT}` : ""}
                      {dayAndTime(it.deletedAt, now)}
                      {DOT}
                      <RemoteText text={it.deviceName} />
                    </>
                  }
                >
                  {awake ? (
                    <>
                      <ActionButton label={`Restore ${escapeRemote(inside(dir, it.path))}`} className={PLAIN_BUTTON} onClick={() => restore(it)}>
                        Restore
                      </ActionButton>
                      <Menu label={`More about ${escapeRemote(inside(dir, it.path))}`} title="Deleted file">
                        <MenuRow icon={Eraser} danger opens onClick={async () => (await erase(ns, it)) && reload()}>
                          Erase for good
                        </MenuRow>
                      </Menu>
                    </>
                  ) : null}
                </ItemRow>
              ))}
            </Items>
          )}
        </Arriving>
        {!awake && items.length > 0 ? (
          <p className={cn(QUIET, ROW_SIDES, "text-pretty")}>
            <Sentence text={`${BRING_BACK}\`lunafold restore <path>\``} />
          </p>
        ) : null}
        {more ? (
          <ActionButton className={cn(PLAIN_BUTTON, "self-start")} onClick={loadMore}>
            Show more
          </ActionButton>
        ) : null}
      </div>
    </Fold>
  );
}
