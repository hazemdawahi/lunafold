import type { GuardConfirmation, Space } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { statusApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { refreshStatus, toast } from "../../state/app.ts";
import { conflictsOf } from "../../files/upload.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton } from "../kit.tsx";

// Mass-delete guard confirmations (files-api.md §8.8): confirming needs a step-up (auth.md §4.4).

const REASON: Record<string, string> = {
  server_threshold: "would delete many tracked files at once",
  client_batch_threshold: "deletes many files in one batch",
  mass_change: "changed many files in a short time",
  recent_other_writer: "overwrites files another device changed moments ago",
};

export async function confirmGuard(g: GuardConfirmation): Promise<void> {
  const ok = await confirm(
    "Apply these changes?",
    `${g.deleteCount} of ${g.trackedCount} files will be deleted or changed. Deleted files stay in history and recently deleted.`,
    "Apply changes",
    true,
  );
  if (!ok) return;
  try {
    await withStepUp(() => statusApi.confirmGuard(g.confirmationId), { reason: "Confirm a large delete" });
    toast("Changes applied.", "success");
  } catch (e) {
    if (isApiError(e, "already_resolved")) toast("Already resolved.");
    else if (isApiError(e, "expired")) toast("This confirmation expired.", "error");
    else if (conflictsOf(e).length > 0 || isApiError(e, "conflict")) toast("The files changed meanwhile; the held changes were dropped.", "error");
    else throw e;
  }
  await refreshStatus().catch(() => undefined);
}

export async function rejectGuard(g: GuardConfirmation): Promise<void> {
  try {
    await statusApi.rejectGuard(g.confirmationId);
    toast("Rejected. The writing device restores the files.");
  } catch (e) {
    if (isApiError(e, "already_resolved")) toast("Already resolved.");
    else throw e;
  }
  await refreshStatus().catch(() => undefined);
}

export function GuardCard({ g, spaces, now }: { g: GuardConfirmation; spaces: Space[]; now: number }) {
  const space = spaces.find((s) => s.spaceId === g.namespace);
  return (
    <section class="input-card" aria-label="Held changes">
      <div style={{ fontWeight: 600 }}>
        <RemoteText text={g.principal.name} /> {REASON[g.reason] ?? g.reason}
      </div>
      <div class="small-text muted">
        {space ? <RemoteText text={space.name} /> : g.namespace} · {g.deleteCount} of {g.trackedCount} files
        {g.changeCount ? ` · ${g.changeCount} changed` : ""} · expires {relativeTime(g.expiresAt, now)}
      </div>
      {g.samplePaths.length ? (
        <ul class="small-text mono" style={{ margin: "6px 0", paddingLeft: "18px" }}>
          {g.samplePaths.slice(0, 8).map((p) => (
            <li key={p}>
              <RemoteText text={p} />
            </li>
          ))}
        </ul>
      ) : null}
      <div class="options">
        <ActionButton class="btn danger block" onClick={() => confirmGuard(g)}>
          Apply changes
        </ActionButton>
        <ActionButton class="btn block" onClick={() => rejectGuard(g)}>
          Reject and restore
        </ActionButton>
      </div>
    </section>
  );
}
