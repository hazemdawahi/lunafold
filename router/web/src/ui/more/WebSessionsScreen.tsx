import type { WebSession } from "../../contract.ts";
import { authApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { formatDateTime, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { signedOut, toast } from "../../state/app.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, Empty, ErrorBanner, Pill, Spinner, TopBar, useAsync } from "../kit.tsx";

// Signed-in browsers (auth.md §5, §11): revoking another session needs a step-up; this one signs out.

export async function signOut(): Promise<void> {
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

export function WebSessionsScreen() {
  const res = useAsync(() => authApi.webSessions(), []);
  const list = [...(res.data?.webSessions ?? [])].sort((a, b) => Number(b.current) - Number(a.current) || b.lastUsedAt - a.lastUsedAt);
  return (
    <div class="screen">
      <TopBar backHref="#/more" title="Signed-in browsers" />
      <div class="content">
        <ErrorBanner error={res.error} onRetry={res.reload} />
        {res.loading && !res.data ? (
          <Empty>
            <Spinner />
          </Empty>
        ) : list.length === 0 ? (
          <Empty>No sessions.</Empty>
        ) : (
          <div class="list">
            {list.map((s) => (
              <div class="list-item" key={s.webSessionId}>
                <span class="main">
                  <span class="title">
                    <RemoteText text={s.userAgent || "Unknown browser"} />
                  </span>
                  <span class="meta">
                    signed in {formatDateTime(s.createdAt)} · active {relativeTime(s.lastUsedAt)} · expires {formatDateTime(s.expiresAt)}
                  </span>
                </span>
                {s.current ? <Pill kind="accent">this browser</Pill> : null}
                <ActionButton class="btn small danger" onClick={() => revokeWebSession(s).then((ok) => ok && !s.current && res.reload())}>
                  Sign out
                </ActionButton>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
