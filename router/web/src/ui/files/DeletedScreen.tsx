import { useState } from "preact/hooks";
import type { DeletedItem } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { isProtectedPath } from "../../files/pathRules.ts";
import { formatDateTime } from "../../lib/format.ts";
import { idempotencyKey } from "../../lib/ulid.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, Empty, ErrorBanner, Spinner, TopBar, useAsync } from "../kit.tsx";
import { href } from "../router.ts";

// Recently deleted, restore, and purge (files-api.md §8.5, §8.9; purge needs a step-up).

export async function restoreDeleted(ns: string, item: DeletedItem): Promise<void> {
  // The last version before the delete is `lastEntry.version`; restore it where it was, only if the path is still free.
  const run = () =>
    filesApi.restore(ns, { idempotencyKey: idempotencyKey(), path: item.path, seq: item.lastEntry.version, base: { absent: true }, recursive: item.lastEntry.kind === "dir" });
  // A folder's protected members need a fresh step-up too (state.md §10.4); the router says so with step_up_required.
  const inside = { reason: "Restore protected files inside this folder", precheck: false };
  await withStepUp(run, (await isProtectedPath(ns, item.path)) ? { reason: "Restore a protected file" } : inside);
  toast("Restored.", "success");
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
  return (
    <div class="screen">
      <TopBar backHref={href(["files", ns], { path: prefix })} title="Recently deleted" />
      <div class="content">
        <ErrorBanner error={res.error} onRetry={res.reload} />
        {res.loading && !res.data ? (
          <Empty>
            <Spinner />
          </Empty>
        ) : items.length === 0 ? (
          <Empty>Nothing was deleted recently.</Empty>
        ) : (
          <div class="list">
            {items.map((it) => (
              <div class="list-item" key={`${it.path}-${it.deletedSeq}`}>
                <span class="main">
                  <span class="title">
                    <RemoteText text={it.path} />
                  </span>
                  <span class="meta">
                    deleted by <RemoteText text={it.deviceName} />, {formatDateTime(it.deletedAt)}
                  </span>
                </span>
                <ActionButton class="btn small" onClick={() => restoreDeleted(ns, it).then(res.reload)}>
                  Restore
                </ActionButton>
                <ActionButton class="btn small danger" onClick={() => purgePaths(ns, [it.path]).then((ok) => ok && res.reload())}>
                  Erase
                </ActionButton>
              </div>
            ))}
          </div>
        )}
        {cursor ? (
          <ActionButton class="btn block" onClick={loadMore}>
            Show more
          </ActionButton>
        ) : null}
      </div>
    </div>
  );
}
