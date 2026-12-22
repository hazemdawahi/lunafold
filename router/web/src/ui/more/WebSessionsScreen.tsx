import { Globe } from "lucide-react";
import type { WebSession } from "../../contract.ts";
import { authApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { DOT, formatDateTime, oneLine, relativeTime } from "../../lib/format.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { signedOut, toast } from "../../state/app.ts";
import { signOutPush } from "../../state/push.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, useAsync } from "../kit.tsx";
import { Chip } from "../sessions/SessionChip.tsx";
import { MoreFrame } from "./MoreFrame.tsx";
import { Failed, Hint, List, ListRow, Loading, SMALL } from "./page.tsx";
import { browserLabel } from "./userAgent.ts";

// Signed-in browsers (auth.md §5, §11): revoking another session needs a step-up; this one signs out.

export async function signOut(): Promise<void> {
  await signOutPush();
  await authApi.logout().catch(() => undefined);
  signedOut();
}

export async function revokeWebSession(s: WebSession): Promise<boolean> {
  if (s.current) {
    if (!(await confirm("Sign out?", "This browser is signed out. Sign in again with your passkey.", "Sign out"))) return false;
    await signOut();
    return true;
  }
  if (!(await confirm("Sign out that browser?", "It must sign in with a passkey again.", "Sign out", true))) return false;
  await withStepUp(() => authApi.deleteWebSession(s.webSessionId), { reason: "Sign out another browser" });
  toast("Signed out.", "success");
  return true;
}

function BrowserRow({ s, onGone }: { s: WebSession; onGone(): void }) {
  // The router keeps the browser's own description of itself; a short name for it is the title where one is known.
  const label = browserLabel(s.userAgent);
  return (
    <ListRow
      icon={Globe}
      title={label ?? <RemoteText text={s.userAgent || "Unknown browser"} />}
      meta={
        <>
          signed in {formatDateTime(s.createdAt)}
          {DOT}
          {oneLine(`active ${relativeTime(s.lastUsedAt)}`)}
          {DOT}expires {formatDateTime(s.expiresAt)}
          {label ? (
            <span data-slot="user-agent" title={escapeRemote(s.userAgent)} className="mt-0.5 line-clamp-2 text-xs leading-4">
              <RemoteText text={s.userAgent} />
            </span>
          ) : null}
        </>
      }
      chips={s.current ? <Chip tone="violet">this browser</Chip> : null}
    >
      <ActionButton variant="danger" size="sm" className={SMALL} onClick={() => revokeWebSession(s).then((ok) => ok && !s.current && onGone())}>
        Sign out
      </ActionButton>
    </ListRow>
  );
}

export function WebSessionsScreen() {
  const res = useAsync(() => authApi.webSessions(), []);
  const list = [...(res.data?.webSessions ?? [])].sort((a, b) => Number(b.current) - Number(a.current) || b.lastUsedAt - a.lastUsedAt);
  return (
    <MoreFrame slot="web-sessions-screen" title="Signed-in browsers" active="web-sessions">
      <Failed error={res.error} onRetry={res.reload} />
      {res.loading && !res.data ? (
        <Loading />
      ) : list.length === 0 ? (
        <Hint>No sessions.</Hint>
      ) : (
        <List aria-label="Signed-in browsers">
          {list.map((s) => (
            <BrowserRow key={s.webSessionId} s={s} onGone={res.reload} />
          ))}
        </List>
      )}
    </MoreFrame>
  );
}
