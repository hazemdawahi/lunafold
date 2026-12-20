import { useState } from "react";
import { Trash2 } from "lucide-react";
import type { CommitResult, DeletedItem } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { isProtectedPath } from "../../files/pathRules.ts";
import { crumbs } from "../../files/paths.ts";
import { DOT, formatDateTime } from "../../lib/format.ts";
import { idempotencyKey } from "../../lib/ulid.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { confirm } from "../dialogs.tsx";
import { useSpaces } from "../hooks.ts";
import { ActionButton, Notice, Spinner, useAsync } from "../kit.tsx";
import { href } from "../router.ts";
import { ScreenHeader } from "../shell/ScreenHeader.tsx";
import { Body, Crumbs, entryIcon, Hint, List, ListRow, Problem, Purpose, ROW_BUTTON, Screen } from "./parts.tsx";
import { restoredText, stillListedText } from "./restored.ts";

// Recently deleted, restore, and purge (files-api.md §8.5, §8.9; purge needs a step-up).

/** Brings a row back as its delete found it (files-api.md §8.5), only if the path is still free. */
export async function restoreDeleted(ns: string, item: DeletedItem): Promise<CommitResult> {
  // The commit before the delete; a folder comes back with what that delete removed below it.
  const run = () =>
    filesApi.restore(ns, { idempotencyKey: idempotencyKey(), path: item.path, seq: item.deletedSeq - 1, base: { absent: true }, recursive: item.lastEntry.kind === "dir" });
  // A folder's protected members need a fresh step-up too (state.md §10.4); the router says so with step_up_required.
  const inside = { reason: "Restore protected files inside this folder", precheck: false };
  return withStepUp(run, (await isProtectedPath(ns, item.path)) ? { reason: "Restore a protected file" } : inside);
}

export async function purgePaths(ns: string, paths: string[]): Promise<boolean> {
  const ok = await confirm(
    "Erase for good?",
    "Every version of these paths is erased from Lunafold, including history. Use this for leaked secrets. This cannot be undone.",
    "Erase forever",
    true,
  );
  if (!ok) return false;
  const key = idempotencyKey();
  const res = await withStepUp(() => filesApi.purge(ns, paths, key), { reason: "Erase files from history" });
  toast(`Erased ${res.purgedVersions} version${res.purgedVersions === 1 ? "" : "s"}.`, "success");
  return true;
}

export function DeletedScreen({ ns, prefix }: { ns: string; prefix: string }) {
  const space = useSpaces().find((s) => s.spaceId === ns);
  const [more, setMore] = useState<DeletedItem[]>([]);
  const [cursor, setCursor] = useState<string | null>(null);
  const res = useAsync(async () => {
    const page = await filesApi.deleted(ns, prefix);
    setMore([]);
    setCursor(page.nextCursor);
    return page;
  }, [ns, prefix]);
  const items = [...(res.data?.items ?? []), ...more];
  const loadMore = async () => {
    if (!cursor) return;
    const page = await filesApi.deleted(ns, prefix, cursor);
    setMore((m) => [...m, ...page.items]);
    setCursor(page.nextCursor);
  };
  // What the last restore brought back. Rows below a restored folder that the list still holds once it is read again
  // were deleted before the folder: the note says so, so that they do not look like a restore that failed.
  const [restored, setRestored] = useState<{ path: string; text: string } | null>(null);
  const below = restored && !res.loading ? items.filter((it) => it.path.startsWith(`${restored.path}/`)).length : 0;
  const restore = async (it: DeletedItem) => {
    setRestored(null);
    const result = await restoreDeleted(ns, it);
    setRestored({ path: it.path, text: restoredText(it.path, result) });
    res.reload();
  };
  const erase = async (it: DeletedItem) => {
    setRestored(null);
    if (await purgePaths(ns, [it.path])) res.reload();
  };
  return (
    <Screen slot="deleted-screen">
      <ScreenHeader backHref={href(["files", ns], { path: prefix })} title="Recently deleted" />
      <Body>
        <Crumbs
          items={[
            { name: <RemoteText text={space?.name ?? "Space"} />, href: href(["files", ns]) },
            ...crumbs(prefix).map((c) => ({ name: <RemoteText text={c.name} />, href: href(["files", ns], { path: c.path }) })),
            { name: "Recently deleted" },
          ]}
        />
        <Purpose>Deleted files stay here for as long as Settings keeps file history. Restore one to bring it back.</Purpose>
        <Problem error={res.error} onRetry={res.reload} />
        {restored ? (
          <Notice tone="info" role="status" data-slot="restored" className="[overflow-wrap:anywhere]">
            <RemoteText text={restored.text} />
            {below ? (
              <>
                {" "}
                <RemoteText text={stillListedText(restored.path, below)} />
              </>
            ) : null}
          </Notice>
        ) : null}
        {res.loading && !res.data ? (
          <Hint>
            <Spinner />
          </Hint>
        ) : items.length === 0 ? (
          res.error ? null : (
            <Hint icon={<Trash2 />}>Nothing was deleted recently.</Hint>
          )
        ) : (
          <List>
            {items.map((it) => {
              const Kind = entryIcon(it.lastEntry);
              return (
                <ListRow
                  key={`${it.path}-${it.deletedSeq}`}
                  icon={<Kind />}
                  tone={it.lastEntry.kind === "dir" ? "violet" : "plain"}
                  title={<RemoteText text={it.path} />}
                  meta={
                    <>
                      {it.lastEntry.kind === "dir" ? `folder${DOT}` : ""}deleted by <RemoteText text={it.deviceName} />
                      {DOT}
                      {formatDateTime(it.deletedAt)}
                    </>
                  }
                >
                  <ActionButton variant="outline" size="sm" className={ROW_BUTTON} onClick={() => restore(it)}>
                    Restore
                  </ActionButton>
                  <ActionButton variant="danger" size="sm" className={ROW_BUTTON} onClick={() => erase(it)}>
                    Erase
                  </ActionButton>
                </ListRow>
              );
            })}
          </List>
        )}
        {cursor ? (
          <ActionButton variant="outline" block onClick={loadMore}>
            Show more
          </ActionButton>
        ) : null}
      </Body>
    </Screen>
  );
}
