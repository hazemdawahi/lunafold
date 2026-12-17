import { useState } from "preact/hooks";
import type { HistoryVersion } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { triggerDownload } from "../../files/download.ts";
import { isProtectedPath } from "../../files/pathRules.ts";
import { baseName, parentOf } from "../../files/paths.ts";
import { formatBytes, formatDateTime } from "../../lib/format.ts";
import { idempotencyKey } from "../../lib/ulid.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, Empty, ErrorBanner, Spinner, TopBar, useAsync } from "../kit.tsx";
import { href } from "../router.ts";

// History and restore (state.md §7.1, §7.3): a restore is a new commit of the path as it was after `seq`.

const OP_TEXT: Record<string, string> = {
  put: "changed",
  mkdir: "created",
  delete: "deleted",
  move_in: "moved here",
  move_out: "moved away",
  copy_in: "copied here",
  restore: "restored",
};

export async function restoreVersion(ns: string, path: string, v: HistoryVersion): Promise<void> {
  const ok = await confirm("Restore this version?", `The file becomes the version of ${formatDateTime(v.committedAt)}. The current version stays in history.`, "Restore");
  if (!ok) return;
  const run = () => filesApi.restore(ns, { idempotencyKey: idempotencyKey(), path, seq: v.seq });
  await ((await isProtectedPath(ns, path)) ? withStepUp(run, { reason: "Restore a protected file" }) : run());
  toast("Restored.", "success");
}

export function HistoryScreen({ ns, path }: { ns: string; path: string }) {
  const [older, setOlder] = useState<HistoryVersion[]>([]);
  const [next, setNext] = useState<number | null | undefined>(undefined);
  const res = useAsync(async () => {
    const page = await filesApi.history(ns, path);
    setOlder([]);
    setNext(page.nextBeforeSeq);
    return page;
  }, [ns, path]);
  const versions = [...(res.data?.versions ?? []), ...older];
  const loadMore = async () => {
    if (!next) return;
    const page = await filesApi.history(ns, path, next);
    setOlder((o) => [...o, ...page.versions]);
    setNext(page.nextBeforeSeq);
  };
  return (
    <div class="screen">
      <TopBar backHref={href(["file", ns], { path })} title="History" sub={<RemoteText text={baseName(path)} />} />
      <div class="content">
        <ErrorBanner error={res.error} onRetry={res.reload} />
        {res.loading && !res.data ? (
          <Empty>
            <Spinner />
          </Empty>
        ) : versions.length === 0 ? (
          <Empty>No history.</Empty>
        ) : (
          <div class="list">
            {versions.map((v, i) => (
              <div class="list-item" key={v.seq}>
                <span class="main">
                  <span class="title">
                    {OP_TEXT[v.op] ?? v.op} by <RemoteText text={v.deviceName} />
                  </span>
                  <span class="meta">
                    {formatDateTime(v.committedAt)}
                    {v.entry && v.entry.kind === "file" ? ` · ${formatBytes(v.entry.size)}` : ""}
                    {v.message ? (
                      <>
                        {" · "}
                        <RemoteText text={v.message} />
                      </>
                    ) : null}
                  </span>
                </span>
                {v.entry && v.entry.kind === "file" ? (
                  <button class="btn small" onClick={() => triggerDownload(filesApi.fileUrl(ns, path, { atSeq: v.seq }), baseName(path))}>
                    Get
                  </button>
                ) : null}
                {i > 0 && v.entry ? (
                  <ActionButton class="btn small" onClick={() => restoreVersion(ns, path, v).then(res.reload)}>
                    Restore
                  </ActionButton>
                ) : null}
              </div>
            ))}
          </div>
        )}
        {next ? (
          <ActionButton class="btn block" onClick={loadMore}>
            Older versions
          </ActionButton>
        ) : null}
        <p class="muted small-text">
          <a href={href(["files", ns], { path: parentOf(path) })}>Back to the folder</a>
        </p>
      </div>
    </div>
  );
}
