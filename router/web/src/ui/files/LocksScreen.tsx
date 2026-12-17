import type { Lock } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { formatDateTime, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, Empty, ErrorBanner, Pill, Spinner, TopBar, useAsync } from "../kit.tsx";
import { useNow } from "../hooks.ts";
import { href } from "../router.ts";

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
  const now = useNow(15_000);
  const res = useAsync(() => filesApi.locks(ns, prefix), [ns, prefix]);
  const locks = res.data?.locks ?? [];
  return (
    <div class="screen">
      <TopBar backHref={href(["files", ns], { path: prefix })} title="Locks" />
      <div class="content">
        <ErrorBanner error={res.error} onRetry={res.reload} />
        {res.loading && !res.data ? (
          <Empty>
            <Spinner />
          </Empty>
        ) : locks.length === 0 ? (
          <Empty>No locks.</Empty>
        ) : (
          <div class="list">
            {locks.map((l) => (
              <div class="list-item" key={l.lockId}>
                <span class="main">
                  <span class="title">
                    <RemoteText text={l.path || "/"} />
                  </span>
                  <span class="meta">
                    {l.reason} · <RemoteText text={l.holder.name} /> ({l.holder.kind}) · expires {relativeTime(l.expiresAt, now)}
                  </span>
                  {l.owner ? (
                    <span class="meta">
                      owner <RemoteText text={l.owner} />
                    </span>
                  ) : null}
                  <span class="meta">since {formatDateTime(l.createdAt)}</span>
                </span>
                {l.informational ? <Pill>info</Pill> : <Pill kind="warn">{l.kind}</Pill>}
                <ActionButton class="btn small danger" onClick={() => forceRelease(ns, l).then((ok) => ok && res.reload())}>
                  Release
                </ActionButton>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
