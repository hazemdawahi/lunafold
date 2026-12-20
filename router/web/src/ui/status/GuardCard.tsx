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
import { Card } from "@/components/ui/card";
import { cn } from "@/lib/utils";
import { CARD } from "../more/page.tsx";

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

/** The most of the held paths a card names; the router sends a sample, not the whole change. */
const SAMPLE_MAX = 8;

/**
 * One held change, in the gold of what waits for the owner. On a wide screen the two answers stand beside the text;
 * on a phone they are under it, one over the other.
 */
export function GuardCard({ g, spaces, now }: { g: GuardConfirmation; spaces: Space[]; now: number }) {
  const space = spaces.find((s) => s.spaceId === g.namespace);
  return (
    <section data-slot="guard-card" aria-label="Held changes" className="min-w-0">
      <Card className={cn(CARD, "border-amber-600/40 bg-amber-500/[0.07] @3xl/page:flex-row @3xl/page:items-center @3xl/page:gap-6 dark:border-brand-gold/40 dark:bg-brand-gold/[0.06]")}>
        <div className="flex min-w-0 flex-1 flex-col gap-1.5">
          <h3 className="text-[15px] leading-snug font-semibold">
            <RemoteText text={g.principal.name} /> {REASON[g.reason] ?? g.reason}
          </h3>
          <p className="text-[13px] leading-5 text-muted-foreground">
            {space ? <RemoteText text={space.name} /> : g.namespace} · {g.deleteCount} of {g.trackedCount} files
            {g.changeCount ? ` · ${g.changeCount} changed` : ""} · expires {relativeTime(g.expiresAt, now)}
          </p>
          {g.samplePaths.length ? (
            <ul aria-label="Some of the files" className="mt-1 flex flex-col gap-0.5 rounded-xl bg-background/70 px-3 py-2 font-mono text-[12.5px] leading-5 [overflow-wrap:anywhere] dark:bg-background/50">
              {g.samplePaths.slice(0, SAMPLE_MAX).map((p) => (
                <li key={p}>
                  <RemoteText text={p} />
                </li>
              ))}
            </ul>
          ) : null}
        </div>
        <div className="flex shrink-0 flex-col gap-2 @md/page:flex-row @3xl/page:w-52 @3xl/page:flex-col">
          <ActionButton variant="danger" className="@md/page:flex-1 @3xl/page:flex-none" onClick={() => confirmGuard(g)}>
            Apply changes
          </ActionButton>
          <ActionButton variant="outline" className="@md/page:flex-1 @3xl/page:flex-none" onClick={() => rejectGuard(g)}>
            Reject and restore
          </ActionButton>
        </div>
      </Card>
    </section>
  );
}
