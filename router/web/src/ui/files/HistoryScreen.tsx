import { useState } from "react";
import { History as HistoryIcon } from "lucide-react";
import type { HistoryVersion } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { triggerDownload } from "../../files/download.ts";
import { isProtectedPath } from "../../files/pathRules.ts";
import { baseName, crumbs, parentOf } from "../../files/paths.ts";
import { DOT, formatBytes, formatDateTime } from "../../lib/format.ts";
import { idempotencyKey } from "../../lib/ulid.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { confirm } from "../dialogs.tsx";
import { useSpaces } from "../hooks.ts";
import { ActionButton, Button, Spinner, useAsync } from "../kit.tsx";
import { href } from "../router.ts";
import { Chip } from "../sessions/SessionChip.tsx";
import { ScreenHeader } from "../shell/ScreenHeader.tsx";
import { Body, Crumbs, Hint, List, ListRow, Problem, ROW_BUTTON, Screen } from "./parts.tsx";

// History and restore (state.md §7.1, §7.3): a restore is a new commit of the path as it was after `seq`.

// In lower case, as every line under a title starts ("deleted by", "copy from", "added").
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
  const result = await ((await isProtectedPath(ns, path)) ? withStepUp(run, { reason: "Restore a protected file" }) : run());
  // Said from what the router put back (files-api.md §8.4): nothing, when the file already was that version.
  const back = result.results.some((r) => r.path === path && r.entry !== null);
  toast(back ? `Restored the version of ${formatDateTime(v.committedAt)}.` : "Nothing to restore: the file already is this version.", "success");
}

export function HistoryScreen({ ns, path }: { ns: string; path: string }) {
  const space = useSpaces().find((s) => s.spaceId === ns);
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
  const name = baseName(path);
  return (
    <Screen slot="history-screen">
      <ScreenHeader backHref={href(["file", ns], { path })} title="History" sub={<RemoteText text={name} className="truncate" />} />
      <Body>
        <Crumbs
          items={[
            { name: <RemoteText text={space?.name ?? "Space"} />, href: href(["files", ns]) },
            ...crumbs(parentOf(path)).map((c) => ({ name: <RemoteText text={c.name} />, href: href(["files", ns], { path: c.path }) })),
            { name: <RemoteText text={name} />, href: href(["file", ns], { path }) },
            { name: "History" },
          ]}
        />
        <Problem error={res.error} onRetry={res.reload} />
        {res.loading && !res.data ? (
          <Hint>
            <Spinner />
          </Hint>
        ) : versions.length === 0 ? (
          res.error ? null : (
            <Hint>No history.</Hint>
          )
        ) : (
          <List>
            {/* A timeline: when each version was made is the row's title, who made it and its size the line under it. */}
            {versions.map((v, i) => (
              <ListRow
                key={v.seq}
                icon={<HistoryIcon />}
                tone={i === 0 ? "violet" : "plain"}
                title={formatDateTime(v.committedAt)}
                meta={
                  <>
                    {OP_TEXT[v.op] ?? v.op} by <RemoteText text={v.deviceName} />
                    {v.entry && v.entry.kind === "file" ? `${DOT}${formatBytes(v.entry.size)}` : ""}
                    {v.message ? (
                      <>
                        {DOT}
                        <RemoteText text={v.message} />
                      </>
                    ) : null}
                  </>
                }
                chips={i === 0 ? <Chip tone="violet">newest</Chip> : null}
              >
                {/* Download last in every row, so that it stands in one place down the list. */}
                {i > 0 && v.entry ? (
                  <ActionButton variant="outline" size="sm" className={ROW_BUTTON} onClick={() => restoreVersion(ns, path, v).then(res.reload)}>
                    Restore
                  </ActionButton>
                ) : null}
                {v.entry && v.entry.kind === "file" ? (
                  <Button variant="outline" size="sm" className={ROW_BUTTON} onClick={() => triggerDownload(filesApi.fileUrl(ns, path, { atSeq: v.seq }), name)}>
                    Download
                  </Button>
                ) : null}
              </ListRow>
            ))}
          </List>
        )}
        {next ? (
          <ActionButton variant="outline" block onClick={loadMore}>
            Older versions
          </ActionButton>
        ) : null}
      </Body>
    </Screen>
  );
}
