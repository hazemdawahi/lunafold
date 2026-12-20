import { Lock as LockIcon } from "lucide-react";
import type { Lock } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { crumbs } from "../../files/paths.ts";
import { DOT, formatDateTime, oneLine, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { confirm } from "../dialogs.tsx";
import { useNow, useSpaces } from "../hooks.ts";
import { ActionButton, Spinner, useAsync } from "../kit.tsx";
import { href } from "../router.ts";
import { Chip } from "../sessions/SessionChip.tsx";
import { ScreenHeader } from "../shell/ScreenHeader.tsx";
import { Body, Crumbs, Hint, List, ListRow, LOCK_HOLDER, LOCK_REASON, Problem, Purpose, ROW_BUTTON, Screen } from "./parts.tsx";

// Locks of a space, including WebDAV locks (files-api.md §8.6); the owner may force-release any of them.

export async function forceRelease(ns: string, l: Lock): Promise<boolean> {
  const ok = await confirm(
    "Release this lock?",
    `The app or device holding it (${l.holder.name}) may still be writing. Release only if it is stuck.`,
    "Release",
    true,
  );
  if (!ok) return false;
  await filesApi.releaseLock(ns, l.lockId, true);
  toast("Lock released.", "success");
  return true;
}

export function LocksScreen({ ns, prefix }: { ns: string; prefix: string }) {
  const space = useSpaces().find((s) => s.spaceId === ns);
  const now = useNow(15_000);
  const res = useAsync(() => filesApi.locks(ns, prefix), [ns, prefix]);
  const locks = res.data?.locks ?? [];
  return (
    <Screen slot="locks-screen">
      <ScreenHeader backHref={href(["files", ns], { path: prefix })} title="Locks" />
      <Body>
        <Crumbs
          items={[
            { name: <RemoteText text={space?.name ?? "Space"} />, href: href(["files", ns]) },
            ...crumbs(prefix).map((c) => ({ name: <RemoteText text={c.name} />, href: href(["files", ns], { path: c.path }) })),
            { name: "Locks" },
          ]}
        />
        <Purpose>An app or a device locks a file while it writes it. A lock ends by itself: release one only if it is stuck.</Purpose>
        <Problem error={res.error} onRetry={res.reload} />
        {res.loading && !res.data ? (
          <Hint>
            <Spinner />
          </Hint>
        ) : locks.length === 0 ? (
          res.error ? null : (
            <Hint icon={<LockIcon />}>No locks.</Hint>
          )
        ) : (
          <List>
            {locks.map((l) => (
              <ListRow
                key={l.lockId}
                icon={<LockIcon />}
                title={<RemoteText text={l.path || "/"} />}
                meta={
                  <>
                    <span className="block">
                      {LOCK_REASON[l.reason] ?? l.reason} by <RemoteText text={l.holder.name} /> ({LOCK_HOLDER[l.holder.kind] ?? l.holder.kind})
                    </span>
                    {l.owner ? (
                      <span className="block">
                        owner <RemoteText text={l.owner} />
                      </span>
                    ) : null}
                    <span className="block">
                      since {formatDateTime(l.createdAt)}
                      {DOT}
                      {oneLine(`${l.expiresAt > now ? "ends" : "ended"} ${relativeTime(l.expiresAt, now)}`)}
                    </span>
                  </>
                }
                chips={l.informational ? <Chip>info</Chip> : <Chip tone="gold">{l.kind === "webdav" ? "WebDAV" : l.kind}</Chip>}
              >
                <ActionButton variant="danger" size="sm" className={ROW_BUTTON} onClick={() => forceRelease(ns, l).then((ok) => ok && res.reload())}>
                  Release
                </ActionButton>
              </ListRow>
            ))}
          </List>
        )}
      </Body>
    </Screen>
  );
}
