import { useState } from "react";
import { Copy } from "lucide-react";
import type { Entry } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { commitOne, deleteChange } from "../../files/fileOps.ts";
import { DOT, formatDateTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { confirm } from "../dialogs.tsx";
import { useSpaces } from "../hooks.ts";
import { ActionButton, Spinner, useAsync } from "../kit.tsx";
import { href } from "../router.ts";
import { ScreenHeader } from "../shell/ScreenHeader.tsx";
import { Body, Crumbs, FOCUS, Hint, List, ListRow, Problem, Purpose, ROW_BUTTON, Screen } from "./parts.tsx";
import { cn } from "@/lib/utils";

// Conflict copies (files-api.md §8.7): resolving is an ordinary commit: delete the copy, or open it and use it.

export function ConflictsScreen({ ns }: { ns: string }) {
  const space = useSpaces().find((s) => s.spaceId === ns);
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
    <Screen slot="conflicts-screen">
      <ScreenHeader backHref={href(["files", ns])} title="Conflict copies" />
      <Body>
        <Crumbs items={[{ name: <RemoteText text={space?.name ?? "Space"} />, href: href(["files", ns]) }, { name: "Conflict copies" }]} />
        <Purpose>When two devices change a file at once, the change that arrives second is saved as a copy. Open a copy to use it, or delete it.</Purpose>
        <Problem error={res.error} onRetry={res.reload} />
        {res.loading && !res.data ? (
          <Hint>
            <Spinner />
          </Hint>
        ) : items.length === 0 ? (
          res.error ? null : (
            <Hint icon={<Copy />}>No conflict copies.</Hint>
          )
        ) : (
          <List>
            {items.map((e) => (
              <ListRow
                key={e.path}
                icon={<Copy />}
                tone="gold"
                title={
                  // The copy opens on the file screen at any width (`full=1`): that is where "Use this version" is.
                  <a href={href(["file", ns], { path: e.path, full: 1 })} className={cn("rounded-sm underline decoration-transparent underline-offset-[3px] transition-colors hover:decoration-current", FOCUS)}>
                    <RemoteText text={e.conflictOf?.path ?? e.path} />
                  </a>
                }
                meta={
                  <>
                    copy from <RemoteText text={e.conflictOf?.deviceName ?? e.deviceName} />
                    {DOT}
                    {formatDateTime(e.conflictOf?.at ?? e.committedAt)}
                  </>
                }
              >
                <ActionButton variant="danger" size="sm" className={ROW_BUTTON} onClick={() => discard(e)}>
                  Delete copy
                </ActionButton>
              </ListRow>
            ))}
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
