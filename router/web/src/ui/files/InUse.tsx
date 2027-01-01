import { Lock as LockIcon, X } from "lucide-react";
import type { Lock } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { lockEnds, lockLine, lockSentence } from "../../files/fileWords.ts";
import { holds } from "../../files/folder.ts";
import { DOT } from "../../lib/format.ts";
import { app } from "../../state/app.ts";
import { useKept } from "../../state/kept.ts";
import { useHasList } from "../../state/list.ts";
import { useStore } from "../../state/store.ts";
import { EMPTY } from "../../state/words.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { confirm } from "../dialogs.tsx";
import { ActionButton } from "../kit.tsx";
import { LABEL, PLAIN_BUTTON, QUIET, ROW_SIDES, ROWS } from "../projects/look.ts";
import { Arriving, SkeletonFiles } from "../projects/skeletons.tsx";
import { Sentence } from "../shared/Lines.tsx";
import { Failed } from "../shared/Page.tsx";
import { ItemRow, Items, QuietLine } from "./parts.tsx";
import { cn } from "@/lib/utils";

// Files in use (files-api.md §8.6): an app, a machine or an agent holds a file while it writes it. That is a line on the
// file or the folder it holds, for as long as it holds. The owner may release any of them; with a list of machines a lock only ends by itself (auth.md §13).

/** Asks, then takes the lock away; true when it is gone. */
export async function release(ns: string, l: Lock): Promise<boolean> {
  const ok = await confirm(
    "Release this file?",
    <>
      <RemoteText text={l.holder.name} /> may still be writing it. It lets go by itself: release it only if it is stuck.
    </>,
    "Release",
    true,
  );
  if (ok) await filesApi.releaseLock(ns, l.lockId, true);
  return ok;
}

/** The id of this browser's own web session: what it has open itself is no news to the owner. */
export const useMe = (): string | null => useStore(app, (s) => s.me?.webSession.webSessionId ?? null);

/** The line of one lock, on the file or, with `whole`, on the folder that it holds with everything in it. */
export function LockLine({ ns, lock, now, whole = false, onReleased }: { ns: string; lock: Lock; now: number; whole?: boolean; onReleased: () => void }) {
  const listed = useHasList();
  return (
    <QuietLine
      data-slot="lock-line"
      icon={LockIcon}
      action={
        listed ? null : (
          <ActionButton className={PLAIN_BUTTON} onClick={async () => (await release(ns, lock)) && onReleased()}>
            Release
          </ActionButton>
        )
      }
    >
      <Sentence text={lockSentence(lock, whole)} /> It {lockEnds(lock, now)}.
    </QuietLine>
  );
}

/** What a lock holds, as the folder that lists it says it. */
const heldIn = (dir: string, l: Lock): string => (l.path === dir ? "This folder" : dir && l.path.startsWith(`${dir}/`) ? l.path.slice(dir.length + 1) : l.path || "Everything");

/** Everything in use in a folder and below it, over the folder's rows: asked for from its menu or by its address. */
export function InUse({ ns, dir, now, onClose, onReleased }: { ns: string; dir: string; now: number; onClose: () => void; onReleased: () => void }) {
  const me = useMe();
  const listed = useHasList();
  const res = useKept(`locks:${ns}:${dir}`, () => filesApi.locks(ns, dir));
  const locks = (res.data?.locks ?? []).filter((l) => holds(l, now, me));
  return (
    <section data-slot="in-use" aria-label="In use" className={cn(ROWS, "gap-1 appear")}>
      <div className={cn("flex min-h-10 items-center gap-3", ROW_SIDES)}>
        <h2 className={cn(LABEL, "flex-1")}>In use</h2>
        <button type="button" aria-label="Close the list of files in use" onClick={onClose} className="-mr-3 grid size-11 place-items-center rounded-full text-muted-foreground outline-none press hover:bg-accent hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50 md:size-10">
          <X aria-hidden="true" className="size-[18px]" />
        </button>
      </div>
      <Arriving waiting={!res.data && !res.error} shape={<SkeletonFiles rows={1} inList />} onAgain={res.reload}>
        {res.error ? (
          <Failed error={res.error} onRetry={res.reload} />
        ) : locks.length === 0 ? (
          <p className={cn(QUIET, ROW_SIDES, "pb-2")}>{EMPTY.locks}</p>
        ) : (
          <Items label="Files in use">
            {locks.map((l) => (
              <ItemRow
                key={l.lockId}
                slot="lock-item"
                icon={LockIcon}
                title={<RemoteText text={heldIn(dir, l)} />}
                meta={
                  <>
                    <Sentence text={lockLine(l)} />
                    {DOT}
                    {lockEnds(l, now)}
                  </>
                }
              >
                {listed ? null : (
                  <ActionButton
                    label={`Release: ${escapeRemote(heldIn(dir, l))}`}
                    className={PLAIN_BUTTON}
                    onClick={async () => {
                      if (!(await release(ns, l))) return;
                      res.reload();
                      onReleased();
                    }}
                  >
                    Release
                  </ActionButton>
                )}
              </ItemRow>
            ))}
          </Items>
        )}
      </Arriving>
    </section>
  );
}
