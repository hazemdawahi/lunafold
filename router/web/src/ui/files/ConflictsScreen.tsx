import { useState } from "preact/hooks";
import type { Entry } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { commitOne, deleteChange } from "../../files/fileOps.ts";
import { formatDateTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, Empty, ErrorBanner, Spinner, TopBar, useAsync } from "../kit.tsx";
import { href } from "../router.ts";

// Conflict copies (files-api.md §8.7): resolving is an ordinary commit — delete the copy, or open it and use it.

export function ConflictsScreen({ ns }: { ns: string }) {
  const [more, setMore] = useState<Entry[]>([]);
  const [cursor, setCursor] = useState<string | null>(null);
  const res = useAsync(async () => {
    const page = await filesApi.conflicts(ns);
    setMore([]);
    setCursor(page.nextCursor);
    return page;
  }, [ns]);
  const items = [...(res.data?.items ?? []), ...more];
  const loadMore = async () => {
    if (!cursor) return;
    const page = await filesApi.conflicts(ns, cursor);
    setMore((m) => [...m, ...page.items]);
    setCursor(page.nextCursor);
  };
  const discard = async (e: Entry) => {
    if (!(await confirm("Delete this conflict copy?", "The original file stays as it is. The copy stays in history.", "Delete copy", true))) return;
    await commitOne(ns, deleteChange(e), "web resolve conflict");
    toast("Conflict copy deleted.", "success");
    res.reload();
  };
  return (
    <div class="screen">
      <TopBar backHref={href(["files", ns])} title="Conflict copies" />
      <div class="content">
        <ErrorBanner error={res.error} onRetry={res.reload} />
        {res.loading && !res.data ? (
          <Empty>
            <Spinner />
          </Empty>
        ) : items.length === 0 ? (
          <Empty>No conflict copies.</Empty>
        ) : (
          <div class="list">
            {items.map((e) => (
              <div class="list-item" key={e.path}>
                <a class="main" href={href(["file", ns], { path: e.path })} style={{ color: "inherit", textDecoration: "none" }}>
                  <span class="title">
                    <RemoteText text={e.conflictOf?.path ?? e.path} />
                  </span>
                  <span class="meta">
                    copy from <RemoteText text={e.conflictOf?.deviceName ?? e.deviceName} />, {formatDateTime(e.conflictOf?.at ?? e.committedAt)}
                  </span>
                </a>
                <ActionButton class="btn small danger" onClick={() => discard(e)}>
                  Delete copy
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
